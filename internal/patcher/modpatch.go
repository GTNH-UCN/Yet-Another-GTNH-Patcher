package patcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
)

// PatchManifest 描述一个版本的完整文件快照，不能只列发生变化的文件。
// Release 从 manifest.json 读取；分支模式从固定提交的 Git Tree 构造同一结构。
type PatchManifest struct {
	Version string              `json:"version"`
	Files   []PatchManifestFile `json:"files"`
}

// PatchManifestFile 描述增量清单中的单个受管文件（mods/*__yagp__.jar 或 config/...）。
type PatchManifestFile struct {
	Path   string `json:"path"`              // 相对 .minecraft 的路径，如 "mods/foo-1.2__yagp__.jar" 或 "config/xxx.cfg"
	SHA256 string `json:"sha256,omitempty"`  // Release 必填的内容摘要；分支模式使用 GitSHA
	GitSHA string `json:"git_sha,omitempty"` // Git Blob SHA-1，包含 Git 对象头，不是文件裸内容的 SHA-1
	Size   int64  `json:"size,omitempty"`    // 文件字节数；Release 必须准确声明，0 仅表示空内容
	URL    string `json:"url"`               // 文件下载 URL
}

// ModPatchMode 表示识别到的远端补丁分发方式。
type ModPatchMode string

const (
	ModPatchUnconfigured ModPatchMode = "unconfigured" // 尚未配置仓库
	ModPatchManifest     ModPatchMode = "manifest"     // Release 增量清单模式 (manifest.json)
	ModPatchArchive      ModPatchMode = "archive"      // Release 压缩包增量比对模式 (.7z/.zip)
	ModPatchGitTree      ModPatchMode = "git_tree"     // 仓库分支树直连增量同步模式
)

// ModPatchCheck 汇总远端 Mod/Config 补丁仓库的可用状态。
type ModPatchCheck struct {
	Mode          ModPatchMode
	Repo          string
	LocalVersion  string
	LocalUpdated  time.Time
	RemoteVersion string
	UpToDate      bool
	Ready         bool
	StatusNote    string

	// 内部载荷，供 SyncModPatch 直接复用避免二次查询
	manifest *PatchManifest
	asset    *netclient.ReleaseAsset
}

// CheckModPatch 检查远端 Mod/Config 补丁仓库状态（兼容尚未就绪或未配置的平滑提示）。
func CheckModPatch(ctx context.Context, client *http.Client, repo, gameDir string) ModPatchCheck {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return ModPatchCheck{
			Mode:       ModPatchUnconfigured,
			Ready:      false,
			StatusNote: "补丁源已停用（可在 [设置] 中填入 owner/repo 启用 __yagp__ 增量同步）",
		}
	}

	res := ModPatchCheck{Repo: repo}
	if gameDir != "" {
		if st, err := LoadState(gameDir); err == nil && st.ModPatchRepo == repo {
			res.LocalVersion = st.ModPatchVersion
			res.LocalUpdated = st.ModPatchUpdatedAt
		}
	}

	// 1. 优先检查 GitHub Releases（manifest.json 或 .7z/.zip 附件）
	if rel, err := netclient.FetchLatestRelease(ctx, client, repo); err == nil && rel != nil {
		for _, a := range rel.Assets {
			if strings.EqualFold(a.Name, "manifest.json") {
				res.Mode = ModPatchManifest
				res.RemoteVersion = rel.TagName
				m, err := fetchManifestAsset(ctx, client, a)
				if err == nil {
					if m.Version == "" {
						m.Version = rel.TagName
					}
					err = validateReleaseManifest(m)
				}
				// 已提供清单的 Release 以清单为准，失败时不能绕过验证去下载整包或分支。
				if err != nil {
					res.StatusNote = "Release 增量清单不可用: " + err.Error()
					return res
				}
				res.RemoteVersion = m.Version
				res.Ready = true
				res.manifest = m
				res.UpToDate = isLocalModPatchClean(gameDir, m) && res.LocalVersion == m.Version
				res.StatusNote = fmt.Sprintf("Release 逐文件增量就绪（共 %d 个文件，仅下载变化项）", len(m.Files))
				return res
			}
		}

		if archAsset, aerr := selectArchiveAsset(rel.Assets); aerr == nil {
			res.Mode = ModPatchArchive
			res.RemoteVersion = rel.TagName
			res.Ready = true
			res.asset = &archAsset
			res.UpToDate = res.LocalVersion != "" && res.LocalVersion == rel.TagName
			res.StatusNote = fmt.Sprintf("Release 压缩包就绪 (%s)", archAsset.Name)
			return res
		}
	}

	// 2. 回退探测仓库默认分支 Git Tree（即使尚未发 Release，只要仓库中有 mods/ 或 config/ 即可增量拉取）
	if treeManifest, commitSHA, terr := fetchRepoTreeManifest(ctx, client, repo); terr == nil && len(treeManifest.Files) > 0 {
		shortSHA := commitSHA
		if len(shortSHA) > 8 {
			shortSHA = shortSHA[:8]
		}
		res.Mode = ModPatchGitTree
		res.RemoteVersion = shortSHA
		res.Ready = true
		res.manifest = treeManifest
		res.UpToDate = isLocalModPatchClean(gameDir, treeManifest) && res.LocalVersion == shortSHA
		res.StatusNote = fmt.Sprintf("分支树增量同步就绪 (%d 个文件)", len(treeManifest.Files))
		return res
	}

	res.Ready = false
	res.StatusNote = fmt.Sprintf("远端仓库 %s 暂未发布补丁资源或尚未公开", repo)
	return res
}

// SyncModPatch 执行 Mod/Config 增量补丁同步：
//   - 对 mods/ 与 config/ 等文件基于文件名与哈希（SHA-256 / Git Blob SHA-1）进行比对，不一致或缺失时优先拉取远端覆盖；
//   - 对本地 mods/*__yagp__.jar 后缀文件执行精确对齐，并迁移历史前缀命名；
//   - approvedLegacyNames 仅允许接管本次向用户展示并确认的旧文件，替代文件同步成功后才删除。
//
// 清单/分支模式在全部下载校验完成后才安装；安装、删除或保存状态失败时可能已有部分变更。
// 调用方必须串行操作同一实例；此函数不提供跨进程锁或整个实例的事务回滚。
func SyncModPatch(
	ctx context.Context,
	proxyState proxy.State,
	threads int,
	check ModPatchCheck,
	gameDir string,
	excludeRootDocs bool,
	approvedLegacyNames []string,
	onProgress func(StageProgress),
) (SyncStats, error) {
	if !check.Ready {
		return SyncStats{}, errors.New(check.StatusNote)
	}
	legacyNames, err := DetectLegacyMods(gameDir)
	if err != nil {
		return SyncStats{}, err
	}
	for _, name := range legacyNames {
		if !slices.Contains(approvedLegacyNames, name) {
			return SyncStats{}, fmt.Errorf("旧模组 %s 尚未确认接管，请重新确认后同步", name)
		}
	}

	var stats SyncStats
	st, err := LoadState(gameDir)
	if err != nil {
		return stats, fmt.Errorf("读取补丁状态失败: %w", err)
	}

	switch check.Mode {
	case ModPatchManifest, ModPatchGitTree:
		if check.manifest == nil {
			return SyncStats{}, errors.New("缺少远端增量清单数据")
		}
		if check.Mode == ModPatchManifest {
			if err := validateReleaseManifest(check.manifest); err != nil {
				return stats, err
			}
		}
		var remoteNames []string
		for _, file := range check.manifest.Files {
			if name, ok := extractManagedModName(normalizeArchivePath(file.Path)); ok {
				remoteNames = append(remoteNames, name)
			}
		}
		if _, err := legacyReplacements(legacyNames, remoteNames); err != nil {
			return stats, err
		}
		stats, err = syncFromManifest(ctx, proxyState, threads, *check.manifest, gameDir, check.Mode == ModPatchManifest, onProgress)
	case ModPatchArchive:
		if check.asset == nil {
			return SyncStats{}, errors.New("缺少远端补丁压缩包元数据")
		}
		stats, err = syncFromArchive(ctx, proxyState, threads, *check.asset, gameDir, excludeRootDocs, onProgress)
	default:
		return SyncStats{}, fmt.Errorf("未知的补丁同步模式: %s", check.Mode)
	}
	if err != nil {
		return stats, err
	}
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	legacyRemoved, err := RemoveLegacyMods(ctx, gameDir, legacyNames, stats.ModFiles)
	stats.LegacyRemoved = len(legacyRemoved)
	if err != nil {
		return stats, err
	}

	// 新受管文件安装成功后，再清理旧版本与历史前缀模组，防止重复加载。
	if onProgress != nil {
		onProgress(StageProgress{
			Stage:       "cleanup",
			Description: "正在核对受管模组并清理旧版本及历史前缀文件...",
			Percent:     0.98,
		})
	}
	removed, cerr := ReconcileManagedMods(ctx, gameDir, stats.ModFiles)
	stats.Removed = len(removed)
	if cerr != nil {
		return stats, cerr
	}

	if err := ctx.Err(); err != nil {
		return stats, err
	}
	st.ModPatchRepo = check.Repo
	st.ModPatchVersion = check.RemoteVersion
	st.ModPatchUpdatedAt = time.Now()
	sort.Strings(stats.ModFiles)
	st.ManagedMods = stats.ModFiles
	if err := SaveState(gameDir, st); err != nil {
		return stats, fmt.Errorf("保存补丁状态失败: %w", err)
	}

	return stats, nil
}

// ReconcileManagedMods 扫描 <gameDir>/mods 目录，移除不在远端名单中的后缀受管 jar 及历史前缀 jar。
// 取消时停止后续删除，并返回此前已删除的文件名。
func ReconcileManagedMods(ctx context.Context, gameDir string, remoteManagedNames []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	modsDir := filepath.Join(gameDir, "mods")
	entries, err := os.ReadDir(modsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	keep := make(map[string]struct{}, len(remoteManagedNames))
	for _, name := range remoteManagedNames {
		keep[name] = struct{}{}
	}

	var removed []string
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if e.IsDir() {
			continue
		}
		name := e.Name()
		_, managed := extractManagedModName("mods/" + name)
		if !managed && !isLegacyManagedModName(name) {
			continue
		}
		if _, ok := keep[name]; ok {
			continue
		}
		if err := os.Remove(filepath.Join(modsDir, name)); err != nil {
			return removed, fmt.Errorf("清理旧版受管模组 %s 失败: %w", name, err)
		}
		removed = append(removed, name)
	}
	return removed, nil
}

// syncFromManifest 先比对本地文件，再统一暂存变化项，最后逐个安装。
// verifySize 用于 Release 的严格大小契约；Git Tree 的完整性由 Git Blob SHA-1 校验。
func syncFromManifest(
	ctx context.Context,
	proxyState proxy.State,
	threads int,
	manifest PatchManifest,
	gameDir string,
	verifySize bool,
	onProgress func(StageProgress),
) (SyncStats, error) {
	var stats SyncStats
	destRootAbs, err := filepath.Abs(gameDir)
	if err != nil {
		return stats, err
	}

	type pendingItem struct {
		entry      PatchManifestFile
		targetPath string
		existed    bool
	}
	var toDownload []pendingItem

	for _, item := range manifest.Files {
		rel := normalizeArchivePath(item.Path)
		if rel == "" {
			continue
		}
		targetPath, jerr := safeJoin(destRootAbs, rel)
		if jerr != nil {
			return stats, jerr
		}
		if modName, ok := extractManagedModName(rel); ok {
			stats.ModFiles = append(stats.ModFiles, modName)
		}

		matched, existed := matchesLocalHash(targetPath, item.SHA256, item.GitSHA)
		if matched && verifySize {
			info, statErr := os.Stat(targetPath)
			matched = statErr == nil && info.Size() == item.Size
		}
		if matched {
			stats.Unchanged++
			continue
		}
		toDownload = append(toDownload, pendingItem{
			entry:      item,
			targetPath: targetPath,
			existed:    existed,
		})
	}

	dlClient := netclient.NewHTTPClient(proxyState, 0)
	totalNeed := len(toDownload)
	if totalNeed == 0 {
		return stats, nil
	}
	if err := os.MkdirAll(destRootAbs, 0o755); err != nil {
		return stats, err
	}
	// 先暂存并校验全部下载，网络或校验失败时保留原有模组及配置。
	stagingDir, err := os.MkdirTemp(destRootAbs, ".yagp-modpatch-*")
	if err != nil {
		return stats, err
	}
	defer os.RemoveAll(stagingDir)

	for i, task := range toDownload {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		basePct := float64(i) / float64(maxInt(totalNeed, 1))
		if onProgress != nil {
			onProgress(StageProgress{
				Stage:       "sync",
				Description: fmt.Sprintf("同步 (%d/%d): %s", i+1, totalNeed, task.entry.Path),
				Percent:     basePct,
				Threads:     threads,
			})
		}

		stagedPath := filepath.Join(stagingDir, fmt.Sprint(i))
		fileThreads := threads
		if verifySize && task.entry.Size == 0 {
			// 空配置没有首字节，Range 探测会被合规服务器以 HTTP 416 拒绝。
			fileThreads = 1
		}
		err := netclient.DownloadURL(ctx, dlClient, fileThreads, task.entry.URL, task.entry.SHA256, stagedPath, func(p netclient.ProgressReport) {
			if onProgress == nil {
				return
			}
			subPct := 0.0
			if p.Total > 0 {
				subPct = float64(p.Downloaded) / float64(p.Total)
			}
			onProgress(StageProgress{
				Stage:       "sync",
				Description: fmt.Sprintf("下载 (%d/%d): %s", i+1, totalNeed, filepath.Base(task.entry.Path)),
				Percent:     (float64(i) + subPct) / float64(maxInt(totalNeed, 1)),
				BytesDone:   p.Downloaded,
				BytesTotal:  p.Total,
				BytesPerSec: p.BytesPerSec,
				Threads:     p.Threads,
			})
		})
		if err != nil {
			return stats, fmt.Errorf("同步文件 %s 失败: %w", task.entry.Path, err)
		}
		if verifySize {
			info, err := os.Stat(stagedPath)
			if err != nil {
				return stats, fmt.Errorf("读取暂存文件 %s 失败: %w", task.entry.Path, err)
			}
			if info.Size() != task.entry.Size {
				return stats, fmt.Errorf("文件 %s 大小不符（期望 %d，实际 %d）", task.entry.Path, task.entry.Size, info.Size())
			}
		}
		if task.entry.GitSHA != "" {
			actual, err := FileGitBlobSHA1(stagedPath)
			if err != nil {
				return stats, fmt.Errorf("校验文件 %s 失败: %w", task.entry.Path, err)
			}
			if !strings.EqualFold(actual, task.entry.GitSHA) {
				return stats, fmt.Errorf("文件 %s 的 Git Blob SHA-1 校验不匹配", task.entry.Path)
			}
		}
	}

	for i, task := range toDownload {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		// 所有下载已校验，但安装不构成事务；此前完成的文件替换不会回滚。
		if err := os.MkdirAll(filepath.Dir(task.targetPath), 0o755); err != nil {
			return stats, err
		}
		if err := os.Rename(filepath.Join(stagingDir, fmt.Sprint(i)), task.targetPath); err != nil {
			return stats, fmt.Errorf("安装文件 %s 失败: %w", task.entry.Path, err)
		}
		if task.existed {
			stats.Updated++
		} else {
			stats.Added++
		}
	}

	return stats, nil
}

func syncFromArchive(
	ctx context.Context,
	proxyState proxy.State,
	threads int,
	asset netclient.ReleaseAsset,
	gameDir string,
	excludeRootDocs bool,
	onProgress func(StageProgress),
) (SyncStats, error) {
	tmpDir, err := os.MkdirTemp("", "yagp-modpatch-*")
	if err != nil {
		return SyncStats{}, err
	}
	defer os.RemoveAll(tmpDir)

	archivePath := filepath.Join(tmpDir, asset.Name)
	err = netclient.DownloadAsset(ctx, proxyState, threads, asset, archivePath, func(p netclient.ProgressReport) {
		if onProgress == nil {
			return
		}
		var pct float64
		if p.Total > 0 {
			pct = float64(p.Downloaded) / float64(p.Total)
		}
		onProgress(StageProgress{
			Stage:       "download",
			Description: fmt.Sprintf("正在多线程下载补丁包 %s", asset.Name),
			Percent:     pct,
			BytesDone:   p.Downloaded,
			BytesTotal:  p.Total,
			BytesPerSec: p.BytesPerSec,
			Threads:     p.Threads,
		})
	})
	if err != nil {
		return SyncStats{}, err
	}

	return ExtractArchive(ctx, archivePath, gameDir, ExtractOptions{
		ExcludeRootDocs: excludeRootDocs,
		IncrementalHash: true,
		OnProgress: func(processed, total int, currentRel string) {
			if onProgress == nil || total <= 0 {
				return
			}
			if processed%10 != 0 && processed != total {
				return
			}
			onProgress(StageProgress{
				Stage:       "sync",
				Description: fmt.Sprintf("增量比对覆盖 (%d/%d): %s", processed, total, currentRel),
				Percent:     float64(processed) / float64(total),
			})
		},
	})
}

func matchesLocalHash(localPath, remoteSHA256, remoteGitSHA string) (matched bool, existed bool) {
	st, err := os.Stat(localPath)
	if err != nil || st.IsDir() {
		return false, false
	}
	if remoteSHA256 != "" {
		cleanExpected := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(remoteSHA256)), "sha256:")
		if actual, herr := FileSHA256(localPath); herr == nil && strings.EqualFold(actual, cleanExpected) {
			return true, true
		}
		return false, true
	}
	if remoteGitSHA != "" {
		if actualGit, herr := FileGitBlobSHA1(localPath); herr == nil && strings.EqualFold(actualGit, remoteGitSHA) {
			return true, true
		}
		return false, true
	}
	return false, true
}

func isLocalModPatchClean(gameDir string, m *PatchManifest) bool {
	if gameDir == "" || m == nil {
		return false
	}
	destAbs, err := filepath.Abs(gameDir)
	if err != nil {
		return false
	}
	remoteManaged := make(map[string]struct{})
	for _, f := range m.Files {
		rel := normalizeArchivePath(f.Path)
		if modName, ok := extractManagedModName(rel); ok {
			remoteManaged[modName] = struct{}{}
		}
		target, err := safeJoin(destAbs, rel)
		if err != nil {
			return false
		}
		if ok, _ := matchesLocalHash(target, f.SHA256, f.GitSHA); !ok {
			return false
		}
		if f.Size > 0 {
			info, err := os.Stat(target)
			if err != nil || info.Size() != f.Size {
				return false
			}
		}
	}

	entries, err := os.ReadDir(filepath.Join(gameDir, "mods"))
	if err == nil {
		for _, e := range entries {
			_, managed := extractManagedModName("mods/" + e.Name())
			if !e.IsDir() && (managed || isLegacyManagedModName(e.Name())) {
				if _, ok := remoteManaged[e.Name()]; !ok {
					return false
				}
			}
		}
	}
	return true
}

func fetchManifestAsset(ctx context.Context, client *http.Client, asset netclient.ReleaseAsset) (*PatchManifest, error) {
	expectedDigest := strings.TrimPrefix(strings.ToLower(asset.Digest), "sha256:")
	if asset.Digest != "" && !isHexDigest(expectedDigest, sha256.Size) {
		return nil, errors.New("manifest.json 附件的 SHA-256 摘要无效")
	}
	type source struct{ url, accept string }
	// 优先公开下载地址，避免读取小清单也消耗 API 配额；网络失败时仍可使用附件 API。
	var sources []source
	if asset.BrowserDownloadURL != "" {
		sources = append(sources, source{asset.BrowserDownloadURL, "application/json"})
	}
	if asset.URL != "" && asset.URL != asset.BrowserDownloadURL {
		sources = append(sources, source{asset.URL, "application/octet-stream"})
	}
	var failures []error
	for _, src := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m, err := readManifestSource(ctx, client, src.url, src.accept, expectedDigest)
		if err == nil {
			return m, nil
		}
		failures = append(failures, err)
	}
	if len(failures) == 0 {
		return nil, errors.New("manifest.json 缺少下载地址")
	}
	return nil, errors.Join(failures...)
}

func readManifestSource(ctx context.Context, client *http.Client, targetURL, accept, expectedDigest string) (*PatchManifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Yet-Another-GTNH-Patcher/"+version.Version)
	req.Header.Set("Accept", accept)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("读取 manifest.json 返回 HTTP %d", resp.StatusCode)
	}
	const maxManifestBytes = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxManifestBytes {
		return nil, errors.New("manifest.json 超过 4 MiB 大小限制")
	}
	if expectedDigest != "" {
		actual := sha256.Sum256(body)
		if hex.EncodeToString(actual[:]) != expectedDigest {
			return nil, errors.New("manifest.json 的 SHA-256 校验不匹配")
		}
	}
	var manifest PatchManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return nil, fmt.Errorf("解析 manifest.json 失败: %w", err)
	}
	return &manifest, nil
}

func fetchRepoTreeManifest(ctx context.Context, client *http.Client, repo string) (*PatchManifest, string, error) {
	// Git Tree 的 sha 是树对象标识，不能作为 Raw 下载的提交版本。
	// 先解析 HEAD 对应的提交及根树，再固定这次同步的完整快照。
	commitReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://api.github.com/repos/%s/commits/HEAD", repo), nil)
	if err != nil {
		return nil, "", err
	}
	commitReq.Header.Set("User-Agent", "Yet-Another-GTNH-Patcher/"+version.Version)
	commitReq.Header.Set("Accept", "application/vnd.github+json")
	commitResp, err := client.Do(commitReq)
	if err != nil {
		return nil, "", err
	}
	var commit struct {
		SHA    string `json:"sha"`
		Commit struct {
			Tree struct {
				SHA string `json:"sha"`
			} `json:"tree"`
		} `json:"commit"`
	}
	if commitResp.StatusCode != http.StatusOK {
		commitResp.Body.Close()
		return nil, "", fmt.Errorf("查询补丁提交: HTTP %d", commitResp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(commitResp.Body, 2<<20)).Decode(&commit)
	commitResp.Body.Close()
	if err != nil {
		return nil, "", err
	}
	if commit.SHA == "" || commit.Commit.Tree.SHA == "" {
		return nil, "", errors.New("远端缺少补丁提交或文件树标识")
	}
	treeURL := fmt.Sprintf("https://api.github.com/repos/%s/git/trees/%s?recursive=1", repo, commit.Commit.Tree.SHA)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, treeURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Yet-Another-GTNH-Patcher/"+version.Version)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var payload struct {
		SHA       string `json:"sha"`
		Truncated bool   `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
			Size int64  `json:"size"`
		} `json:"tree"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		return nil, "", err
	}
	if payload.Truncated || payload.SHA != commit.Commit.Tree.SHA {
		return nil, "", errors.New("远端文件树不完整，拒绝同步和清理")
	}

	var files []PatchManifestFile
	for _, node := range payload.Tree {
		if node.Type != "blob" {
			continue
		}
		rel := normalizeArchivePath(node.Path)
		top := strings.SplitN(rel, "/", 2)[0]
		if _, ok := knownMCRootEntries[strings.ToLower(top)]; !ok {
			continue
		}
		// 对 mods/ 目录，仅接管以 __yagp__.jar 结尾的模组。
		if strings.EqualFold(top, "mods") {
			if _, ok := extractManagedModName(rel); !ok {
				continue
			}
		}
		// 固定提交的 Raw 地址支持 Range，分片请求无需消耗 Contents API 配额。
		rawURL := url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: fmt.Sprintf("/%s/%s/%s", repo, commit.SHA, rel)}
		files = append(files, PatchManifestFile{
			Path:   rel,
			GitSHA: node.SHA,
			Size:   node.Size,
			URL:    rawURL.String(),
		})
	}
	return &PatchManifest{
		Version: commit.SHA,
		Files:   files,
	}, commit.SHA, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
