package patcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

// PreparedModPatch 固定一次远端快照及确认名单。调用方在取消、完成或丢弃计划时必须 Close。
// GameDir 和确认名单供界面展示；执行依据使用内部副本，调用方修改展示字段不会扩大授权。
type PreparedModPatch struct {
	GameDir           string
	LegacyNames       []string
	ClearManagedNames []string
	root              *instanceRoot
	check             ModPatchCheck
	proxyState        proxy.State
	threads           int
	excludeRootDocs   bool
	legacyNames       []string
	removalNames      []string
	remoteNames       []string
	archiveEntries    []archiveEntry
	archiveCloser     io.Closer
	archiveTemp       string
	closed            bool
}

// Close 释放准备阶段持有的目录、归档及临时下载资源；可重复调用。
func (p *PreparedModPatch) Close() error {
	if p == nil || p.closed {
		return nil
	}
	p.closed = true
	var errs []error
	if p.archiveCloser != nil {
		errs = append(errs, p.archiveCloser.Close())
	}
	if p.root != nil {
		errs = append(errs, p.root.root.Close())
	}
	if p.archiveTemp != "" {
		errs = append(errs, os.RemoveAll(p.archiveTemp))
	}
	return errors.Join(errs...)
}

// PrepareModPatch 在实例写入前固定远端快照，检查路径、只读目标、替代关系并生成本次确认名单。
// 归档模式仅在系统临时目录下载并读取条目；成功返回后资源所有权移交调用方。
func PrepareModPatch(ctx context.Context, proxyState proxy.State, threads int, check ModPatchCheck, gameDir string, excludeRootDocs bool, onProgress func(StageProgress)) (prepared *PreparedModPatch, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if !check.Ready {
		return nil, errors.New(check.StatusNote)
	}
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return nil, err
	}
	root.modPatch = true
	p := &PreparedModPatch{GameDir: root.path, root: root, check: check, proxyState: proxyState, threads: threads, excludeRootDocs: excludeRootDocs}
	defer func() {
		if prepared == nil {
			err = errors.Join(err, p.Close())
		}
	}()
	if _, err = LoadState(root.path); err != nil {
		return nil, fmt.Errorf("读取补丁状态失败: %w", err)
	}
	switch check.Mode {
	case ModPatchManifest, ModPatchGitTree:
		if check.manifest == nil {
			return nil, errors.New("缺少远端增量清单数据")
		}
		snapshot := *check.manifest
		snapshot.Files = slices.Clone(check.manifest.Files)
		p.check.manifest = &snapshot
		if check.Mode == ModPatchManifest {
			err = validateReleaseManifest(&snapshot)
		} else {
			err = validatePatchPaths(snapshot.Files)
		}
		if err != nil {
			return nil, err
		}
		for _, file := range snapshot.Files {
			if name, ok := extractManagedModName(file.Path); ok {
				p.remoteNames = append(p.remoteNames, name)
			}
		}
	case ModPatchArchive:
		if check.asset == nil {
			return nil, errors.New("缺少远端补丁压缩包元数据")
		}
		asset := *check.asset
		p.check.asset = &asset
		p.archiveTemp, err = os.MkdirTemp("", "yagp-modpatch-*")
		if err != nil {
			return nil, err
		}
		archivePath := filepath.Join(p.archiveTemp, filepath.Base(asset.Name))
		err = netclient.DownloadAsset(ctx, proxyState, threads, asset, archivePath, func(report netclient.ProgressReport) {
			if onProgress == nil {
				return
			}
			pct := 0.0
			if report.Total > 0 {
				pct = float64(report.Downloaded) / float64(report.Total)
			}
			onProgress(StageProgress{Stage: "download", Description: "正在准备补丁包 " + asset.Name, Percent: pct, BytesDone: report.Downloaded, BytesTotal: report.Total, BytesPerSec: report.BytesPerSec, Threads: report.Threads})
		})
		if err != nil {
			return nil, err
		}
		p.archiveEntries, p.archiveCloser, err = readArchiveEntries(archivePath)
		if err != nil {
			return nil, err
		}
		p.archiveEntries, err = prepareArchiveEntries(p.archiveEntries, ExtractOptions{ExcludeRootDocs: excludeRootDocs}, true)
		if err != nil {
			return nil, err
		}
		for _, entry := range p.archiveEntries {
			if !entry.isDir && !entry.skipped {
				if name, ok := extractManagedModName(entry.relPath); ok {
					p.remoteNames = append(p.remoteNames, name)
				}
			}
		}
	default:
		return nil, fmt.Errorf("未知的补丁同步模式: %s", check.Mode)
	}
	sort.Strings(p.remoteNames)
	// 零受管快照仅清理已受管文件，不接管任何普通手动模组。
	if len(p.remoteNames) > 0 {
		p.legacyNames, err = DetectLegacyMods(root.path)
		if err != nil {
			return nil, err
		}
		if _, err = legacyReplacements(p.legacyNames, p.remoteNames); err != nil {
			return nil, err
		}
	}
	p.removalNames, err = managedRemovalNames(root, p.remoteNames)
	if err != nil {
		return nil, err
	}
	if err = p.preflight(ctx); err != nil {
		return nil, err
	}
	p.LegacyNames = slices.Clone(p.legacyNames)
	if len(p.remoteNames) == 0 {
		p.ClearManagedNames = slices.Clone(p.removalNames)
	}
	return p, nil
}

// checkRemovalDependencies 在准备及删除前分别检查，防止保留文件依赖将被清理的链接项。
func (p *PreparedModPatch) checkRemovalDependencies() error {
	removals, err := p.root.removalEntries(append(slices.Clone(p.removalNames), p.legacyNames...))
	if err != nil {
		return err
	}
	if len(removals) == 0 {
		return nil
	}
	if p.check.Mode == ModPatchArchive {
		for _, entry := range p.archiveEntries {
			if !entry.isDir && !entry.skipped {
				if err := p.root.checkRemovalDependency(entry.relPath, removals); err != nil {
					return err
				}
			}
		}
	} else {
		for _, file := range p.check.manifest.Files {
			if err := p.root.checkRemovalDependency(file.Path, removals); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *PreparedModPatch) preflight(ctx context.Context) error {
	if err := p.checkRemovalDependencies(); err != nil {
		return err
	}
	if p.check.Mode == ModPatchArchive {
		if err := preflightArchiveTargets(ctx, p.root, p.archiveEntries, true); err != nil {
			return err
		}
	} else {
		targets := make(map[string]string)
		for _, file := range p.check.manifest.Files {
			if err := ctx.Err(); err != nil {
				return err
			}
			resolved, err := p.root.resolve(file.Path)
			if err != nil {
				return fmt.Errorf("检查路径 %s 失败: %w", file.Path, err)
			}
			key := strings.ToLower(resolved)
			if previous, ok := targets[key]; ok {
				return fmt.Errorf("补丁路径指向同一目标: %s 与 %s", previous, file.Path)
			}
			targets[key] = file.Path
			info, err := p.root.root.Stat(resolved)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("检查文件 %s 失败: %w", file.Path, err)
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("目标不是普通文件: %s", file.Path)
			}
			if info.Mode().Perm()&0222 == 0 {
				matched, _, err := p.root.matches(file.Path, file.SHA256, file.GitSHA)
				if err != nil {
					return err
				}
				if !matched {
					return fmt.Errorf("目标文件为只读，请先自行调整权限: %s", file.Path)
				}
			}
		}
	}
	for _, name := range append(slices.Clone(p.removalNames), p.legacyNames...) {
		if err := p.root.checkWritableTarget("mods/" + name); err != nil {
			return err
		}
	}
	return p.root.checkWritableTarget(StateFileName)
}

func sameNames(left, right []string) bool {
	left = slices.Clone(left)
	right = slices.Clone(right)
	sort.Strings(left)
	sort.Strings(right)
	return slices.Equal(left, right)
}

// ApplyPreparedModPatch 应用已准备且已确认的快照；只删除计划中固定的文件名。
// 调用方负责 Close。安装不是全实例事务，错误返回时统计保留已经完成的操作。
func ApplyPreparedModPatch(ctx context.Context, p *PreparedModPatch, approvedLegacyNames, approvedClearManagedNames []string, onProgress func(StageProgress)) (SyncStats, error) {
	var stats SyncStats
	if p == nil || p.closed {
		return stats, errors.New("补丁计划已关闭或不存在")
	}
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	if !sameNames(p.legacyNames, approvedLegacyNames) {
		return stats, errors.New("尚未确认完整的手动模组接管名单，请重新确认")
	}
	if len(p.remoteNames) == 0 && !sameNames(p.removalNames, approvedClearManagedNames) {
		return stats, errors.New("清空受管模组的精确文件名单尚未确认")
	}
	if len(p.remoteNames) > 0 {
		current, err := DetectLegacyMods(p.root.path)
		if err != nil {
			return stats, err
		}
		if !sameNames(current, p.legacyNames) {
			return stats, errors.New("实例已变化，请重新确认手动模组名单")
		}
	}
	current, err := managedRemovalNames(p.root, p.remoteNames)
	if err != nil {
		return stats, err
	}
	if !sameNames(current, p.removalNames) {
		return stats, errors.New("实例已变化，请重新确认受管模组清理名单")
	}
	if err = p.preflight(ctx); err != nil {
		return stats, err
	}
	// 一键更新会先写入汉化状态，此处必须重新读取，不能用准备阶段的旧状态覆盖。
	st, err := LoadState(p.root.path)
	if err != nil {
		return stats, fmt.Errorf("读取补丁状态失败: %w", err)
	}
	if p.check.Mode == ModPatchArchive {
		stats, err = applyPreparedArchiveEntries(ctx, p.root, p.archiveEntries, ExtractOptions{ExcludeRootDocs: p.excludeRootDocs, IncrementalHash: true, OnProgress: func(processed, total int, rel string) {
			if onProgress != nil && total > 0 {
				onProgress(StageProgress{Stage: "extract", Description: fmt.Sprintf("安装补丁 (%d/%d): %s", processed, total, rel), Percent: float64(processed) / float64(total)})
			}
		}})
	} else {
		stats, err = syncFromManifest(ctx, p.proxyState, p.threads, *p.check.manifest, p.root, p.check.Mode == ModPatchManifest, onProgress)
	}
	if err != nil {
		return stats, err
	}
	if err = ctx.Err(); err != nil {
		return stats, err
	}
	current, err = managedRemovalNames(p.root, p.remoteNames)
	if err != nil {
		return stats, err
	}
	if !sameNames(current, p.removalNames) {
		return stats, errors.New("实例已变化，请重新确认受管模组清理名单")
	}
	if err = p.checkRemovalDependencies(); err != nil {
		return stats, err
	}
	removedLegacy, err := RemoveLegacyMods(ctx, p.root.path, p.legacyNames, p.remoteNames)
	stats.LegacyRemoved = len(removedLegacy)
	if err != nil {
		return stats, err
	}
	if onProgress != nil {
		onProgress(StageProgress{Stage: "cleanup", Description: "正在清理本次计划中的旧版受管模组...", Percent: 0.98})
	}
	removed, err := removeManagedNames(ctx, p.root, p.removalNames)
	stats.Removed = len(removed)
	if err != nil {
		return stats, err
	}
	if err = ctx.Err(); err != nil {
		return stats, err
	}
	st.ModPatchRepo = p.check.Repo
	st.ModPatchVersion = p.check.RemoteVersion
	st.ModPatchUpdatedAt = time.Now()
	st.ManagedMods = slices.Clone(p.remoteNames)
	if err = SaveState(p.root.path, st); err != nil {
		return stats, fmt.Errorf("保存补丁状态失败: %w", err)
	}
	return stats, nil
}
