package patcher

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
)

// PatchManifest 描述 main 提交中的完整客户端快照；目录用于还原空目录。
type PatchManifest struct {
	SchemaVersion int                 `json:"schema_version"`
	Files         []PatchManifestFile `json:"files"`
	Directories   []string            `json:"directories"`
}

// PatchManifestFile 描述实例相对路径及内容；URL 只由固定提交构造，不从远端 JSON 接收。
type PatchManifestFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	URL    string `json:"-"`
}

// UnmarshalJSON 要求每个条目显式声明 size，并拒绝旧协议下载地址等未知字段。
func (f *PatchManifestFile) UnmarshalJSON(data []byte) error {
	var wire struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Size   *int64 `json:"size"`
	}
	if err := json.Unmarshal(data, &wire, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if wire.Size == nil {
		return errors.New("清单文件必须声明 size")
	}
	*f = PatchManifestFile{Path: wire.Path, SHA256: wire.SHA256, Size: *wire.Size}
	return nil
}

// ModPatchMode 表示补丁源是否配置及完整清单模式。
type ModPatchMode string

const (
	ModPatchUnconfigured ModPatchMode = "unconfigured"
	ModPatchManifest     ModPatchMode = "manifest"
)

// ModPatchCheck 保存一次 main 检查的固定提交快照。
type ModPatchCheck struct {
	Mode          ModPatchMode
	Repo          string
	LocalVersion  string
	LocalUpdated  time.Time
	RemoteVersion string
	UpToDate      bool
	Ready         bool
	StatusNote    string
	manifest      *PatchManifest
}

// CheckModPatch 固定 main 提交并读取 v2 清单；任何错误均停止，不回退旧发布模式。
func CheckModPatch(ctx context.Context, client *http.Client, repo, gameDir string) (ModPatchCheck, error) {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return ModPatchCheck{Mode: ModPatchUnconfigured, StatusNote: "补丁源已停用"}, nil
	}
	result := ModPatchCheck{Mode: ModPatchManifest, Repo: repo}
	if gameDir != "" {
		state, err := LoadState(gameDir)
		if err != nil {
			return result, err
		}
		if state.ModPatchRepo == repo {
			result.LocalVersion, result.LocalUpdated = state.ModPatchVersion, state.ModPatchUpdatedAt
		}
	}
	revision, err := resolveMainRevision(ctx, client, repo)
	if err != nil {
		return result, fmt.Errorf("查询补丁 main 提交失败: %w", err)
	}
	result.RemoteVersion = revision
	body, err := readPatchMetadata(ctx, client, patchRawURL(repo, revision, "manifest.json"), "application/vnd.github+json", 4<<20)
	if err != nil {
		return result, fmt.Errorf("读取 main 清单失败: %w", err)
	}
	var manifest PatchManifest
	// 不能用后一个 files 覆盖前一个，否则被丢弃的清单项会成为删除候选。
	err = json.Unmarshal(body, &manifest, json.RejectUnknownMembers(true))
	if err == nil {
		err = validateManifest(&manifest)
	}
	if err != nil {
		result.StatusNote = "main 完整清单不可用: " + err.Error()
		return result, errors.New(result.StatusNote)
	}
	for i := range manifest.Files {
		manifest.Files[i].URL = patchRawURL(repo, revision, manifest.Files[i].Path)
	}
	result.manifest, result.Ready = &manifest, true
	if result.LocalVersion == revision {
		result.UpToDate, err = isLocalModPatchClean(ctx, gameDir, &manifest)
		if err != nil {
			return result, fmt.Errorf("检查本地补丁内容失败: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	result.StatusNote = fmt.Sprintf("main 完整清单就绪（%d 个文件，仅下载变化项）", len(manifest.Files))
	return result, nil
}

func patchRawURL(repo, revision, rel string) string {
	u := url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + repo + "/" + revision + "/" + rel}
	return u.String()
}

type patchHTTPStatusError struct {
	status int
}

func (e *patchHTTPStatusError) Error() string {
	return fmt.Sprintf("读取补丁元数据返回 HTTP %d", e.status)
}

// resolveMainRevision 只在 REST 配额受限时改用 Git 引用公告；两条路径均固定 main 提交。
func resolveMainRevision(ctx context.Context, client *http.Client, repo string) (string, error) {
	body, err := readPatchMetadata(ctx, client, "https://api.github.com/repos/"+repo+"/commits/main", "application/vnd.github+json", 2<<20)
	var status *patchHTTPStatusError
	if errors.As(err, &status) && (status.status == http.StatusForbidden || status.status == http.StatusTooManyRequests) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		advertisement, fallbackErr := readPatchMetadata(ctx, client, "https://github.com/"+repo+".git/info/refs?service=git-upload-pack", "application/x-git-upload-pack-advertisement", 2<<20)
		if fallbackErr == nil {
			var revision string
			revision, fallbackErr = mainFromGitAdvertisement(advertisement)
			if fallbackErr == nil {
				return revision, nil
			}
		}
		return "", errors.Join(err, fmt.Errorf("读取 Git main 引用失败: %w", fallbackErr))
	}
	if err != nil {
		return "", err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(body, &commit); err != nil {
		return "", err
	}
	if !isHexDigest(commit.SHA, 20) {
		return "", errors.New("补丁 main 提交标识无效")
	}
	return commit.SHA, nil
}

// mainFromGitAdvertisement 解析 Git smart HTTP v0 的 pkt-line，不以 HEAD 猜测 main。
func mainFromGitAdvertisement(body []byte) (string, error) {
	packet := func() ([]byte, error) {
		if len(body) < 4 {
			return nil, errors.New("Git 引用公告被截断")
		}
		length, err := strconv.ParseUint(string(body[:4]), 16, 16)
		if err != nil || length > uint64(len(body)) || (length > 0 && length < 4) {
			return nil, errors.New("Git 引用公告包含无效 pkt-line 长度")
		}
		if length == 0 {
			body = body[4:]
			return nil, nil
		}
		line := body[4:length]
		body = body[length:]
		return line, nil
	}
	header, err := packet()
	if err != nil {
		return "", err
	}
	if string(header) != "# service=git-upload-pack\n" {
		return "", errors.New("Git 引用公告服务标识无效")
	}
	separator, err := packet()
	if err != nil || separator != nil {
		return "", errors.New("Git 引用公告缺少服务分隔符")
	}
	revision := ""
	for {
		line, err := packet()
		if err != nil {
			return "", err
		}
		if line == nil {
			if len(body) != 0 || revision == "" {
				return "", errors.New("Git 引用公告缺少唯一 main 引用或含尾随内容")
			}
			return revision, nil
		}
		if strings.HasPrefix(string(line), "ERR ") {
			return "", fmt.Errorf("Git 引用查询失败: %s", strings.TrimSpace(string(line)))
		}
		ref, _, _ := strings.Cut(string(line), "\x00")
		fields := strings.Fields(ref)
		if len(fields) != 2 || !isHexDigest(fields[0], 20) {
			return "", errors.New("Git 引用公告包含无效引用")
		}
		if fields[1] == "refs/heads/main" {
			if revision != "" {
				return "", errors.New("Git 引用公告包含重复 main 引用")
			}
			revision = fields[0]
		}
	}
}

func readPatchMetadata(ctx context.Context, client *http.Client, target, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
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
	if resp.StatusCode != http.StatusOK {
		return nil, &patchHTTPStatusError{status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("补丁元数据超过大小限制")
	}
	return body, nil
}

func isLocalModPatchClean(ctx context.Context, gameDir string, manifest *PatchManifest) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if gameDir == "" {
		return false, nil
	}
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return false, err
	}
	defer root.root.Close()
	return root.verifyManifest(ctx, manifest)
}

func (root *instanceRoot) verifyManifest(ctx context.Context, manifest *PatchManifest) (bool, error) {
	if err := root.checkLayout(); err != nil {
		return false, err
	}
	if err := root.validateTargets(ctx, manifest); err != nil {
		return false, err
	}
	ignored, _, err := readIgnore(ctx, root)
	if err != nil {
		return false, err
	}
	local, err := scanMods(ctx, root)
	if err != nil {
		return false, err
	}
	if len(removalCandidates(local, manifest, ignored)) != 0 {
		return false, nil
	}
	for _, file := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		var id fileIdentity
		found := false
		if name, ok := modRelativePath(file.Path); ok {
			id, found = lookupInventory(local, name)
		}
		if !found {
			id, err = identify(ctx, root, file.Path)
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
		}
		if id.info == nil || !strings.EqualFold(id.digest, file.SHA256) || id.size != file.Size {
			return false, nil
		}
	}
	for _, dir := range manifest.Directories {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		info, err := root.stat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
}
