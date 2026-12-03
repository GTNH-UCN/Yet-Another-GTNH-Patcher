package patcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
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
	var commit struct {
		SHA string `json:"sha"`
	}
	body, err := readPatchJSON(ctx, client, "https://api.github.com/repos/"+repo+"/commits/main", 2<<20)
	if err == nil {
		err = json.Unmarshal(body, &commit)
	}
	if err != nil {
		return result, fmt.Errorf("查询补丁 main 提交失败: %w", err)
	}
	if !isHexDigest(commit.SHA, 20) {
		return result, errors.New("补丁 main 提交标识无效")
	}
	result.RemoteVersion = commit.SHA
	body, err = readPatchJSON(ctx, client, patchRawURL(repo, commit.SHA, "manifest.json"), 4<<20)
	var manifest PatchManifest
	if err == nil {
		decoder := json.NewDecoder(strings.NewReader(string(body)))
		decoder.DisallowUnknownFields()
		err = decoder.Decode(&manifest)
		if err == nil {
			var extra any
			if tail := decoder.Decode(&extra); tail != io.EOF {
				err = errors.New("清单包含多余 JSON 内容")
			}
		}
	}
	if err == nil {
		err = validateManifest(&manifest)
	}
	if err != nil {
		result.StatusNote = "main 完整清单不可用: " + err.Error()
		return result, errors.New(result.StatusNote)
	}
	for i := range manifest.Files {
		manifest.Files[i].URL = patchRawURL(repo, commit.SHA, manifest.Files[i].Path)
	}
	result.manifest, result.Ready = &manifest, true
	result.UpToDate = result.LocalVersion == commit.SHA && isLocalModPatchClean(ctx, gameDir, &manifest)
	result.StatusNote = fmt.Sprintf("main 完整清单就绪（%d 个文件，仅下载变化项）", len(manifest.Files))
	return result, nil
}

func patchRawURL(repo, revision, rel string) string {
	u := url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + repo + "/" + revision + "/" + rel}
	return u.String()
}

func readPatchJSON(ctx context.Context, client *http.Client, target string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Yet-Another-GTNH-Patcher/"+version.Version)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("读取补丁元数据返回 HTTP %d", resp.StatusCode)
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

func isLocalModPatchClean(ctx context.Context, gameDir string, manifest *PatchManifest) bool {
	if gameDir == "" {
		return false
	}
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return false
	}
	defer root.root.Close()
	root.modPatch = true
	ignored, _, err := readIgnore(ctx, root)
	if err != nil {
		return false
	}
	local, err := scanMods(ctx, root)
	if err != nil {
		return false
	}
	if len(removalCandidates(local, manifest, ignored)) != 0 {
		return false
	}
	for _, file := range manifest.Files {
		digest, err := root.digest(ctx, file.Path)
		if err != nil || !strings.EqualFold(digest, file.SHA256) {
			return false
		}

		info, err := root.stat(file.Path)
		if err != nil || info.Size() != file.Size {
			return false
		}
	}
	for _, dir := range manifest.Directories {
		if ctx.Err() != nil {
			return false
		}
		info, err := root.stat(dir)
		if err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}
