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

	// 内部载荷，供准备与执行阶段复用同一远端快照
	manifest *PatchManifest
	asset    *netclient.ReleaseAsset
}

// CheckModPatch 检查远端 Mod/Config 补丁仓库状态（兼容尚未就绪或未配置的平滑提示）。
func CheckModPatch(ctx context.Context, client *http.Client, repo, gameDir string) (ModPatchCheck, error) {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return ModPatchCheck{
			Mode:       ModPatchUnconfigured,
			Ready:      false,
			StatusNote: "补丁源已停用（可在 [设置] 中填入 owner/repo 启用 __yagp__ 增量同步）",
		}, nil
	}

	res := ModPatchCheck{Repo: repo}
	if gameDir != "" {
		st, err := LoadState(gameDir)
		if err != nil {
			return res, fmt.Errorf("读取补丁状态失败: %w", err)
		}
		if st.ModPatchRepo == repo {
			res.LocalVersion = st.ModPatchVersion
			res.LocalUpdated = st.ModPatchUpdatedAt
		}
	}

	// 1. 优先检查 GitHub Releases（manifest.json 或 .7z/.zip 附件）
	rel, err := netclient.FetchLatestRelease(ctx, client, repo)
	if err != nil && !errors.Is(err, netclient.ErrNoPublishedRelease) {
		return res, fmt.Errorf("查询补丁 Release 失败: %w", err)
	}
	if err == nil && rel != nil {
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
					return res, errors.New(res.StatusNote)
				}
				res.RemoteVersion = m.Version
				res.Ready = true
				res.manifest = m
				res.UpToDate = isLocalModPatchClean(gameDir, m) && res.LocalVersion == m.Version
				res.StatusNote = fmt.Sprintf("Release 逐文件增量就绪（共 %d 个文件，仅下载变化项）", len(m.Files))
				return res, nil
			}
		}

		if archAsset, aerr := selectArchiveAsset(rel.Assets); aerr == nil {
			res.Mode = ModPatchArchive
			res.RemoteVersion = rel.TagName
			res.Ready = true
			res.asset = &archAsset
			res.UpToDate = res.LocalVersion != "" && res.LocalVersion == rel.TagName
			res.StatusNote = fmt.Sprintf("Release 压缩包就绪 (%s)", archAsset.Name)
			return res, nil
		}
	}

	// 2. 回退探测仓库默认分支 Git Tree（即使尚未发 Release，只要仓库中有 mods/ 或 config/ 即可增量拉取）
	treeManifest, commitSHA, terr := fetchRepoTreeManifest(ctx, client, repo)
	if terr != nil {
		return res, fmt.Errorf("查询补丁分支失败: %w", terr)
	}
	if len(treeManifest.Files) > 0 {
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
		return res, nil
	}

	res.Ready = false
	res.StatusNote = fmt.Sprintf("远端仓库 %s 没有可同步的补丁文件", repo)
	return res, nil
}

// managedRemovalNames 同时核对实际文件身份，避免大小写不敏感文件系统上的别名被误删。
func managedRemovalNames(root *instanceRoot, remote []string) ([]string, error) {
	dir, err := root.open("mods")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	actualNames := make(map[string]bool, len(entries))
	for _, entry := range entries {
		actualNames[entry.Name()] = true
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		_, managed := extractManagedModName("mods/" + name)
		if !managed && !isLegacyManagedModName(name) {
			continue
		}
		keep := false
		for _, candidate := range remote {
			if candidate == name {
				keep = true
				break
			}
			if !actualNames[candidate] && strings.EqualFold(candidate, name) {
				actual, aerr := root.stat("mods/" + name)
				wanted, werr := root.stat("mods/" + candidate)
				if aerr == nil && werr == nil && os.SameFile(actual, wanted) {
					keep = true
					break
				}
			}
		}
		if !keep {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func removeManagedNames(ctx context.Context, root *instanceRoot, names []string) ([]string, error) {
	var removed []string
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if err := root.checkWritableTarget("mods/" + name); err != nil {
			return removed, err
		}
		if err := root.remove("mods/" + name); err != nil {
			return removed, fmt.Errorf("清理受管模组 %s 失败: %w", name, err)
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
	root *instanceRoot,
	verifySize bool,
	onProgress func(StageProgress),
) (SyncStats, error) {
	var stats SyncStats
	type pendingItem struct {
		entry   PatchManifestFile
		existed bool
	}
	var toDownload []pendingItem

	for _, item := range manifest.Files {
		rel := normalizeArchivePath(item.Path)
		if rel == "" {
			continue
		}
		targetPath, jerr := root.resolve(rel)
		if jerr != nil {
			return stats, jerr
		}
		if modName, ok := extractManagedModName(rel); ok {
			stats.ModFiles = append(stats.ModFiles, modName)
		}

		matched, existed, matchErr := root.matches(rel, item.SHA256, item.GitSHA)
		if matchErr != nil {
			return stats, fmt.Errorf("检查文件 %s 失败: %w", rel, matchErr)
		}
		if matched && verifySize {
			info, statErr := root.root.Stat(targetPath)
			matched = statErr == nil && info.Size() == item.Size
		}
		if matched {
			stats.Unchanged++
			continue
		}
		if err := root.checkWritableTarget(rel); err != nil {
			return stats, err
		}
		toDownload = append(toDownload, pendingItem{
			entry:   item,
			existed: existed,
		})
	}

	dlClient := netclient.NewHTTPClient(proxyState, 0)
	totalNeed := len(toDownload)
	if totalNeed == 0 {
		return stats, nil
	}
	// 先暂存并校验全部下载，网络或校验失败时保留原有模组及配置。
	stagingDir, err := os.MkdirTemp("", "yagp-modpatch-*")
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
		if task.entry.Size == 0 {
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
		staged, err := os.Open(filepath.Join(stagingDir, fmt.Sprint(i)))
		if err != nil {
			return stats, fmt.Errorf("读取暂存文件 %s 失败: %w", task.entry.Path, err)
		}
		_, installErr := root.writeStream(ctx, task.entry.Path, staged, false)
		closeErr := staged.Close()
		if installErr != nil {
			return stats, fmt.Errorf("安装文件 %s 失败: %w", task.entry.Path, installErr)
		}
		if closeErr != nil {
			return stats, closeErr
		}
		if task.existed {
			stats.Updated++
		} else {
			stats.Added++
		}
	}

	return stats, nil
}

func isLocalModPatchClean(gameDir string, m *PatchManifest) bool {
	if gameDir == "" || m == nil {
		return false
	}
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return false
	}
	defer root.root.Close()
	root.modPatch = true
	var remote []string
	for _, f := range m.Files {
		if name, ok := extractManagedModName(f.Path); ok {
			remote = append(remote, name)
		}
		matched, _, err := root.matches(f.Path, f.SHA256, f.GitSHA)
		if err != nil || !matched {
			return false
		}
		if f.Size > 0 {
			info, err := root.stat(f.Path)
			if err != nil || info.Size() != f.Size {
				return false
			}
		}
	}
	names, err := managedRemovalNames(root, remote)
	return err == nil && len(names) == 0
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
		rel := node.Path
		if !isPatchPayload(rel, false) {
			continue
		}
		if err := validatePortablePath(rel); err != nil {
			return nil, "", err
		}
		if !isHexDigest(node.SHA, 20) {
			return nil, "", fmt.Errorf("补丁文件缺少有效的 Git Blob SHA-1: %s", rel)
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
	if len(files) > 0 {
		if err := validatePatchPaths(files); err != nil {
			return nil, "", err
		}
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
