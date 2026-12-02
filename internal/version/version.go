package version

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// 编译期可通过 -ldflags "-X github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version.Version=..." 注入。
var (
	Version   = "0.2.0"
	Commit    = "dev"
	BuildTime = "local"
)

// UpdateLevel 表示客户端启动自检后的升级策略等级。
type UpdateLevel int

const (
	UpdateNone     UpdateLevel = iota // 已是最新版本（current >= latest_version）
	UpdateOptional                    // 有新版本但未达弹窗阈值（prompt_version <= current < latest_version）
	UpdatePrompt                      // 达到提示升级阈值（force_version <= current < prompt_version），弹窗提醒但可跳过
	UpdateForce                       // 低于最低强制兼容版本（current < force_version），强制拦截升级
)

// RemoteManifest 对应 GitHub 仓库根目录中的 version.json。
type RemoteManifest struct {
	LatestVersion string   `json:"latest_version"`
	PromptVersion string   `json:"prompt_version"`
	ForceVersion  string   `json:"force_version"`
	ReleaseURL    string   `json:"release_url,omitempty"`
	Changelog     []string `json:"changelog,omitempty"`
}

// CheckResult 汇总本地版本与远端 version.json 的比对结果。
type CheckResult struct {
	CurrentVersion string
	Manifest       RemoteManifest
	Level          UpdateLevel
	Unpublished    bool // 远端仓库尚未发布 version.json（例如新仓库初始化前）
}

// SemVer 表示语义化版本号 Major.Minor.Patch[-PreRelease]。
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	PreRelease string
}

// ParseSemVer 解析形如 "0.1.0" 或 "v1.2.3-beta.1" 的语义化版本号。
func ParseSemVer(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if s == "" {
		return SemVer{}, errors.New("版本号为空")
	}

	// 剥离构建元数据 +build
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}

	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
		if pre == "" {
			return SemVer{}, fmt.Errorf("无效的预发布后缀: %q", raw)
		}
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("版本号必须符合 Major.Minor.Patch 格式: %q", raw)
	}

	nums := make([]int, 3)
	for i, part := range parts {
		if part == "" {
			return SemVer{}, fmt.Errorf("版本号段为空: %q", raw)
		}
		v, err := strconv.Atoi(part)
		if err != nil || v < 0 {
			return SemVer{}, fmt.Errorf("无效的版本号数字 %q: %w", raw, err)
		}
		nums[i] = v
	}

	return SemVer{
		Major:      nums[0],
		Minor:      nums[1],
		Patch:      nums[2],
		PreRelease: pre,
	}, nil
}

// Compare 比较两个语义化版本号：v < other 返回 -1，相等返回 0，v > other 返回 1。
func (v SemVer) Compare(other SemVer) int {
	if v.Major != other.Major {
		return cmpInt(v.Major, other.Major)
	}
	if v.Minor != other.Minor {
		return cmpInt(v.Minor, other.Minor)
	}
	if v.Patch != other.Patch {
		return cmpInt(v.Patch, other.Patch)
	}
	// 正式版高于预发布版：1.0.0 > 1.0.0-rc.1
	if v.PreRelease == "" && other.PreRelease == "" {
		return 0
	}
	if v.PreRelease == "" {
		return 1
	}
	if other.PreRelease == "" {
		return -1
	}
	return strings.Compare(v.PreRelease, other.PreRelease)
}

func (v SemVer) String() string {
	base := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.PreRelease != "" {
		return base + "-" + v.PreRelease
	}
	return base
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	return 1
}

// ValidateManifest 校验 version.json 字段完整性及版本单调约束（force <= prompt <= latest）。
func ValidateManifest(m RemoteManifest) error {
	latest, err := ParseSemVer(m.LatestVersion)
	if err != nil {
		return fmt.Errorf("latest_version 无效: %w", err)
	}
	prompt, err := ParseSemVer(m.PromptVersion)
	if err != nil {
		return fmt.Errorf("prompt_version 无效: %w", err)
	}
	force, err := ParseSemVer(m.ForceVersion)
	if err != nil {
		return fmt.Errorf("force_version 无效: %w", err)
	}

	if force.Compare(prompt) > 0 {
		return fmt.Errorf("force_version (%s) 不能高于 prompt_version (%s)", force, prompt)
	}
	if prompt.Compare(latest) > 0 {
		return fmt.Errorf("prompt_version (%s) 不能高于 latest_version (%s)", prompt, latest)
	}
	return nil
}

// Evaluate 根据本地版本与远端 version.json 计算升级动作等级。
func Evaluate(currentRaw string, m RemoteManifest) (CheckResult, error) {
	if err := ValidateManifest(m); err != nil {
		return CheckResult{}, err
	}
	cur, err := ParseSemVer(currentRaw)
	if err != nil {
		return CheckResult{}, fmt.Errorf("当前版本号无效: %w", err)
	}
	latest, _ := ParseSemVer(m.LatestVersion)
	prompt, _ := ParseSemVer(m.PromptVersion)
	force, _ := ParseSemVer(m.ForceVersion)

	res := CheckResult{
		CurrentVersion: cur.String(),
		Manifest:       m,
		Level:          UpdateNone,
	}

	switch {
	case cur.Compare(force) < 0:
		res.Level = UpdateForce
	case cur.Compare(prompt) < 0:
		res.Level = UpdatePrompt
	case cur.Compare(latest) < 0:
		res.Level = UpdateOptional
	default:
		res.Level = UpdateNone
	}
	return res, nil
}

// CheckRemote 从 GitHub 仓库拉取 version.json 并评估升级状态。
// 优先访问免配额的 raw.githubusercontent.com，失败时回退至 GitHub REST API Raw 模式。
// 仅返回升级策略与下载页面地址，不下载或替换当前可执行文件；取消时返回上下文错误。
func CheckRemote(ctx context.Context, client *http.Client, repo, branch string) (CheckResult, error) {
	if strings.TrimSpace(branch) == "" {
		branch = "main"
	}
	endpoints := []struct {
		url    string
		accept string
	}{
		{
			url:    fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/version.json", repo, branch),
			accept: "application/json",
		},
		{
			url:    fmt.Sprintf("https://api.github.com/repos/%s/contents/version.json?ref=%s", repo, branch),
			accept: "application/vnd.github.raw+json",
		},
	}

	var lastErr error
	sawNotFound := false
	for _, ep := range endpoints {
		if err := ctx.Err(); err != nil {
			return CheckResult{}, err
		}
		body, status, err := fetchBytes(ctx, client, ep.url, ep.accept)
		if err != nil {
			lastErr = err
			continue
		}
		if status == http.StatusNotFound {
			sawNotFound = true
			continue
		}
		// 若共享代理节点触发了 api.github.com 匿名限流 (403/429)，且 Raw 端点已确认 404，保留 404 语义
		if (status == http.StatusForbidden || status == http.StatusTooManyRequests) && sawNotFound {
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("HTTP %d (%s)", status, ep.url)
			continue
		}

		var manifest RemoteManifest
		if err := json.Unmarshal(body, &manifest); err != nil {
			lastErr = fmt.Errorf("解析远端 version.json 失败: %w", err)
			continue
		}
		if strings.TrimSpace(manifest.ReleaseURL) == "" {
			manifest.ReleaseURL = fmt.Sprintf("https://github.com/%s/releases/latest", repo)
		}
		return Evaluate(Version, manifest)
	}

	// 取消优先于此前的 404，不能把中断的检测报告成“尚未发布”。
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}
	if sawNotFound {
		return CheckResult{
			CurrentVersion: Version,
			Level:          UpdateNone,
			Unpublished:    true,
		}, nil
	}
	if lastErr == nil {
		lastErr = errors.New("无法获取远端版本清单")
	}
	return CheckResult{}, lastErr
}

func fetchBytes(ctx context.Context, client *http.Client, url, accept string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Yet-Another-GTNH-Patcher/"+Version)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}
