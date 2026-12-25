package patcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

// PreparedModPatch 固定清单、本地文件身份和待删除列表；调用方在结束或取消时必须 Close。
// RemovalPaths 是 mods 相对路径的展示副本，修改它不会扩大执行范围。
type PreparedModPatch struct {
	GameDir        string
	RemovalPaths   []string
	root           *instanceRoot
	check          ModPatchCheck
	proxyState     proxy.State
	threads        int
	removalPaths   []string
	ignored        []string
	ignoreIdentity fileIdentity
	local          map[string]fileIdentity
	targets        map[string]fileIdentity
	closed         bool
}

// Close 释放实例目录句柄，可重复调用。
func (p *PreparedModPatch) Close() error {
	if p == nil || p.closed {
		return nil
	}
	p.closed = true
	return p.root.root.Close()
}

// PrepareModPatch 只读预检完整快照并生成删除候选，不写入忽略名单或游戏文件。
func PrepareModPatch(ctx context.Context, proxyState proxy.State, threads int, check ModPatchCheck, gameDir string) (prepared *PreparedModPatch, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if !check.Ready || check.Mode != ModPatchManifest || check.manifest == nil {
		return nil, errors.New("缺少可用的 v2 完整清单")
	}
	snapshot := *check.manifest
	snapshot.Files = slices.Clone(snapshot.Files)
	snapshot.Directories = slices.Clone(snapshot.Directories)
	if err = validateManifest(&snapshot); err != nil {
		return nil, err
	}
	check.manifest = &snapshot
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return nil, err
	}
	p := &PreparedModPatch{GameDir: root.path, root: root, check: check, proxyState: proxyState, threads: threads, targets: map[string]fileIdentity{}}
	defer func() {
		if prepared == nil {
			err = errors.Join(err, p.Close())
		}
	}()
	if err = root.checkLayout(); err != nil {
		return nil, err
	}
	if err = root.validateTargets(ctx, &snapshot); err != nil {
		return nil, err
	}
	if _, err = root.loadState(); err != nil {
		return nil, err
	}
	if p.ignored, p.ignoreIdentity, err = readIgnore(ctx, root); err != nil {
		return nil, err
	}
	if p.local, err = scanMods(ctx, root); err != nil {
		return nil, err
	}
	p.removalPaths = removalCandidates(p.local, &snapshot, p.ignored)
	p.RemovalPaths = slices.Clone(p.removalPaths)
	for _, file := range snapshot.Files {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		id, e := identifyFromInventory(ctx, root, p.local, file.Path)
		if e != nil {
			return nil, e
		}
		p.targets[file.Path] = id
		if id.info != nil && (!strings.EqualFold(id.digest, file.SHA256) || id.size != file.Size) {
			if e = root.checkWritableTarget(file.Path); e != nil {
				return nil, e
			}
		}
	}
	for _, dir := range snapshot.Directories {
		info, e := root.stat(dir)
		if e == nil && !info.IsDir() {
			return nil, fmt.Errorf("目录目标已是文件: %s", dir)
		}
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
	}
	if err = root.checkWritableTarget(StateFileName); err != nil {
		return nil, err
	}
	return p, nil
}

// RefreshPreparedAfterTranslation 在一键汉化成功后重新预检目标，保持固定清单与删除授权不变。
// 汉化可能覆盖配置，因此只允许目标身份刷新；忽略名单及清理候选发生变化仍须重新确认。
func RefreshPreparedAfterTranslation(ctx context.Context, p *PreparedModPatch) error {
	if p == nil || p.closed {
		return errors.New("补丁计划已关闭或不存在")
	}
	if err := p.recheck(ctx, false); err != nil {
		return err
	}
	next, err := PrepareModPatch(ctx, p.proxyState, p.threads, p.check, p.GameDir)
	if err != nil {
		return err
	}
	defer next.Close()
	if !sameNames(next.removalPaths, p.removalPaths) || !sameIdentity(next.ignoreIdentity, p.ignoreIdentity) {
		return errors.New("汉化后清理候选或忽略列表已变化，请重新确认")
	}
	for _, name := range p.removalPaths {
		if !sameIdentity(next.local[name], p.local[name]) {
			return fmt.Errorf("汉化后待清理文件 %s 已变化", name)
		}
	}
	p.targets = next.targets
	p.local = next.local
	return nil
}

func (p *PreparedModPatch) recheck(ctx context.Context, targets bool) error {
	if err := p.root.checkLayout(); err != nil {
		return err
	}
	ignored, id, err := readIgnore(ctx, p.root)
	if err != nil {
		return err
	}
	if !sameNames(ignored, p.ignored) || !sameIdentity(id, p.ignoreIdentity) {
		return errors.New("实例已变化：忽略列表已修改，请重新检查")
	}
	local, err := scanMods(ctx, p.root)
	if err != nil {
		return err
	}
	if !sameNames(removalCandidates(local, p.check.manifest, p.ignored), p.removalPaths) {
		return errors.New("实例已变化：待清理文件列表已修改，请重新确认")
	}
	for _, name := range p.removalPaths {
		if !sameIdentity(local[name], p.local[name]) {
			return fmt.Errorf("实例已变化：待清理文件 %s 已修改", name)
		}
	}
	// 已忽略文件也参与身份校验，避免后台替换链接改变清理安全性。
	for _, name := range p.ignored {
		remote := false
		for _, file := range p.check.manifest.Files {
			if instancePathKey(file.Path) == instancePathKey("mods/"+name) {
				remote = true
				break
			}
		}
		if remote {
			continue
		}
		current, _ := lookupInventory(local, name)
		previous, _ := lookupInventory(p.local, name)
		if !sameIdentity(current, previous) {
			return fmt.Errorf("实例已变化：忽略文件 %s 已修改", name)
		}
	}
	if targets {
		for rel, original := range p.targets {
			current, e := identifyFromInventory(ctx, p.root, local, rel)
			if e != nil {
				return e
			}
			if !sameIdentity(current, original) {
				return fmt.Errorf("实例已变化：目标 %s 已修改", rel)
			}
		}
	}
	return nil
}

func (p *PreparedModPatch) checkDependencies(deleted []string) error {
	if len(deleted) == 0 {
		return nil
	}
	removals, err := p.root.removalEntries(deleted)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, file := range p.check.manifest.Files {
		keep[file.Path] = true
	}
	for _, name := range p.ignored {
		// 过时忽略记录不形成依赖；父目录被普通文件替代时，原文件也已不存在。
		// 这里只探测存在性，仍由下面的依赖检查约束实例边界和大小写别名。
		_, err := os.Stat(filepath.Join(p.root.path, "mods", filepath.FromSlash(name)))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("检查忽略文件 %s 失败: %w", name, err)
		}
		keep["mods/"+name] = true
	}
	deletedSet := map[string]bool{}
	for _, name := range deleted {
		deletedSet[name] = true
	}
	for name := range p.local {
		if !deletedSet[name] {
			keep["mods/"+name] = true
		}
	}
	for rel := range keep {
		if err = p.root.checkRemovalDependency(rel, removals); err != nil {
			return err
		}
	}
	return nil
}

// acceptInstalledAliases 更新由本次受控替换改变内容的本地别名，仍核实链接本身及解析目标未变。
func (p *PreparedModPatch) acceptInstalledAliases(ctx context.Context, file PatchManifestFile) error {
	installed, err := identify(ctx, p.root, file.Path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(installed.digest, file.SHA256) || installed.size != file.Size {
		return fmt.Errorf("安装后校验失败: %s", file.Path)
	}
	p.targets[file.Path] = installed
	installedTarget, err := p.root.root.Stat(installed.resolved)
	if err != nil {
		return err
	}
	for name, prior := range p.local {
		if prior.resolved != installed.resolved {
			continue
		}
		current, err := identify(ctx, p.root, "mods/"+name)
		if err != nil {
			return err
		}
		if current.resolved != prior.resolved || current.link != prior.link || !strings.EqualFold(current.digest, file.SHA256) || current.size != file.Size {
			return fmt.Errorf("安装期间本地别名 %s 已变化", name)
		}
		if prior.link != "" {
			if !os.SameFile(prior.info, current.info) {
				return fmt.Errorf("安装期间链接 %s 已替换", name)
			}
		} else if !os.SameFile(current.info, installedTarget) {
			return fmt.Errorf("安装期间文件别名 %s 已替换", name)
		}
		p.local[name] = current
	}
	return nil
}

type stagedFile struct {
	entry   PatchManifestFile
	path    string
	existed bool
}

func (p *PreparedModPatch) stage(ctx context.Context, temp string, progress func(StageProgress)) ([]stagedFile, SyncStats, error) {
	var stats SyncStats
	var pending []stagedFile
	for _, file := range p.check.manifest.Files {
		id := p.targets[file.Path]
		if id.info != nil && strings.EqualFold(id.digest, file.SHA256) && id.size == file.Size {
			stats.Unchanged++
			continue
		}
		pending = append(pending, stagedFile{entry: file, path: filepath.Join(temp, fmt.Sprint(len(pending))), existed: id.info != nil})
	}
	client := netclient.NewHTTPClient(p.proxyState, 0)
	defer client.CloseIdleConnections()
	for i, item := range pending {
		if err := ctx.Err(); err != nil {
			return nil, stats, err
		}
		threads := p.threads
		if item.entry.Size == 0 {
			threads = 1
		}
		err := netclient.DownloadURL(ctx, client, threads, item.entry.Size, item.entry.URL, item.entry.SHA256, item.path, func(report netclient.ProgressReport) {
			if progress != nil {
				fraction := 1.0
				if report.Total > 0 {
					fraction = float64(report.Downloaded) / float64(report.Total)
				}
				progress(StageProgress{Stage: "download", Description: fmt.Sprintf("下载 (%d/%d): %s", i+1, len(pending), item.entry.Path), Percent: 0.85 * (float64(i) + fraction) / float64(len(pending)), BytesDone: report.Downloaded, BytesTotal: report.Total, BytesPerSec: report.BytesPerSec, Threads: report.Threads})
			}
		})
		if err != nil {
			return nil, stats, fmt.Errorf("下载 %s 失败: %w", item.entry.Path, err)
		}
		info, err := os.Stat(item.path)
		if err != nil {
			return nil, stats, err
		}
		if info.Size() != item.entry.Size {
			return nil, stats, fmt.Errorf("文件 %s 大小不符", item.entry.Path)
		}
	}
	return pending, stats, nil
}

// ApplyPreparedModPatch 只应用精确划分为删除及忽略的确认列表。
// 先校验全部下载并持久备份，再写入忽略名单、安装、清理；失败保留备份供人工恢复。
func ApplyPreparedModPatch(ctx context.Context, p *PreparedModPatch, deleted, ignored []string, progress func(StageProgress)) (stats SyncStats, err error) {
	if p == nil || p.closed {
		return stats, errors.New("补丁计划已关闭或不存在")
	}
	if err = ctx.Err(); err != nil {
		return stats, err
	}
	partition := append(slices.Clone(deleted), ignored...)
	if !sameNames(partition, p.removalPaths) {
		return stats, errors.New("删除与忽略选择必须精确覆盖本次候选列表")
	}
	if err = p.recheck(ctx, true); err != nil {
		return stats, err
	}
	if err = p.checkDependencies(deleted); err != nil {
		return stats, err
	}
	deleted, err = p.orderDeletions(deleted)
	if err != nil {
		return stats, err
	}
	for _, name := range deleted {
		if err = p.root.checkWritableRemoval("mods/" + name); err != nil {
			return stats, err
		}
	}
	merged := append(slices.Clone(p.ignored), ignored...)
	sort.Strings(merged)
	merged = slices.Compact(merged)
	ignoreChanged := !sameNames(merged, p.ignored)
	var ignoreContent string
	if ignoreChanged {
		ignoreContent = strings.Join(merged, "\n") + "\n"
		// 读取时会剥离一个 UTF-8 BOM，首个文件名本身含 BOM 时需另加文件头。
		if strings.HasPrefix(ignoreContent, "\ufeff") {
			ignoreContent = "\ufeff" + ignoreContent
		}
		if len(ignoreContent) > maxIgnoreBytes {
			return stats, errors.New("合并后的忽略列表超过 1 MiB，请先精简 mods/.yagcignore")
		}
		if err = p.root.checkWritableTarget(IgnorePath); err != nil {
			return stats, err
		}
	}
	temp, err := os.MkdirTemp("", "yagp-modpatch-*")
	if err != nil {
		return stats, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(temp)) }()
	pending, stats, err := p.stage(ctx, temp, progress)
	if err != nil {
		return stats, err
	}
	if err = p.recheck(ctx, true); err != nil {
		return stats, err
	}
	if err = p.checkDependencies(deleted); err != nil {
		return stats, err
	}
	if progress != nil {
		progress(StageProgress{Stage: "backup", Description: "正在复核并备份将要修改的文件", Percent: 0.85})
	}
	journal, err := p.backup(ctx, pending, deleted, ignoreChanged)
	if journal != nil {
		stats.BackupPath = journal.absolutePath
	}
	if err != nil {
		return stats, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, journal.finish("failed", err.Error()))
		}
	}()
	if err = p.recheck(ctx, true); err != nil {
		return stats, err
	}
	if ignoreChanged {
		if err = journal.before(IgnorePath); err != nil {
			return stats, err
		}
		if _, err = p.root.writeStream(ctx, IgnorePath, strings.NewReader(ignoreContent), false); err != nil {
			return stats, err
		}
		if err = journal.after(IgnorePath); err != nil {
			return stats, err
		}
		p.ignored = merged
		_, p.ignoreIdentity, err = readIgnore(ctx, p.root)
		if err != nil {
			return stats, err
		}
		// 新忽略项不再参与待清理扫描，但原候选身份继续由本次删除列表保护。
		p.removalPaths = slices.Clone(deleted)
	}
	for _, dir := range p.check.manifest.Directories {
		if err = ctx.Err(); err != nil {
			return stats, err
		}
		resolved, e := payloadTarget(p.root, dir)
		if e != nil {
			return stats, e
		}
		if err = p.root.root.MkdirAll(resolved, 0755); err != nil {
			return stats, err
		}
	}
	for i, item := range pending {
		if err = ctx.Err(); err != nil {
			return stats, err
		}
		current, e := identify(ctx, p.root, item.entry.Path)
		if e != nil {
			return stats, e
		}
		if !sameIdentity(current, p.targets[item.entry.Path]) {
			return stats, fmt.Errorf("实例已变化：安装目标 %s 已修改", item.entry.Path)
		}
		if _, err = payloadTarget(p.root, item.entry.Path); err != nil {
			return stats, err
		}
		if err = journal.before(item.entry.Path); err != nil {
			return stats, err
		}
		file, e := os.Open(item.path)
		if e != nil {
			return stats, e
		}
		_, err = p.root.writeStream(ctx, item.entry.Path, file, false)
		closeErr := file.Close()
		if err != nil {
			return stats, fmt.Errorf("写入补丁文件 %s 失败: %w", item.entry.Path, errors.Join(err, closeErr))
		}
		// 替换已生效，后续取消或校验失败也必须如实报告。
		if item.existed {
			stats.Updated++
		} else {
			stats.Added++
		}
		if closeErr != nil {
			return stats, closeErr
		}
		if err = p.acceptInstalledAliases(ctx, item.entry); err != nil {
			return stats, err
		}
		if err = journal.after(item.entry.Path); err != nil {
			return stats, err
		}
		if progress != nil {
			progress(StageProgress{Stage: "install", Description: fmt.Sprintf("安装 (%d/%d): %s", i+1, len(pending), item.entry.Path), Percent: 0.85 + 0.12*float64(i+1)/float64(len(pending))})
		}
	}
	if progress != nil {
		progress(StageProgress{Stage: "cleanup", Description: "正在清理已确认的 Mod 文件", Percent: 0.98})
	}
	// 清理旧版前必须确认原有目标和本轮已安装目标仍完整。
	if err = p.recheck(ctx, true); err != nil {
		return stats, err
	}
	if err = p.checkDependencies(deleted); err != nil {
		return stats, err
	}
	for _, name := range deleted {
		if err = ctx.Err(); err != nil {
			return stats, err
		}
		rel := "mods/" + name
		current, e := identify(ctx, p.root, rel)
		if e != nil {
			return stats, e
		}
		if !sameIdentity(current, p.local[name]) {
			return stats, fmt.Errorf("实例已变化：待删除文件 %s 已修改", name)
		}
		if _, err = payloadTarget(p.root, rel); err != nil {
			return stats, err
		}
		if err = journal.before(rel); err != nil {
			return stats, err
		}
		if err = p.root.remove(rel); err != nil {
			return stats, err
		}
		stats.Removed++
		if err = journal.after(rel); err != nil {
			return stats, err
		}
	}
	if progress != nil {
		progress(StageProgress{Stage: "verify", Description: "正在验证完整客户端文件", Percent: 0.99})
	}
	clean, err := p.root.verifyManifest(ctx, p.check.manifest)
	if err != nil {
		return stats, err
	}
	if !clean {
		return stats, errors.New("同步后文件验证未通过，未保存成功状态")
	}
	if err = ctx.Err(); err != nil {
		return stats, err
	}
	state, err := p.root.loadState()
	if err != nil {
		return stats, err
	}
	state.ModPatchRepo = p.check.Repo
	state.ModPatchVersion = p.check.RemoteVersion
	state.ModPatchUpdatedAt = time.Now()
	if err = ctx.Err(); err != nil {
		return stats, err
	}
	if err = p.root.saveState(state); err != nil {
		return stats, fmt.Errorf("保存补丁状态失败: %w", err)
	}
	if err = journal.finish("complete", ""); err != nil {
		return stats, err
	}
	if progress != nil {
		progress(StageProgress{Stage: "complete", Description: "补丁已验证，实例状态已保存", Percent: 1})
	}
	return stats, nil
}
