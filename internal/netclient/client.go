package netclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
)

const (
	minMultipartSize    = 256 * 1024 // 小于 256 KiB 的小文件直接单流下载，避免多余握手开销
	minChunkSize        = 256 * 1024 // 每个分片最小 256 KiB
	downloadIdleTimeout = 60 * time.Second
)

// ErrNoPublishedRelease 表示列表请求成功，但仓库没有公开发布的版本。
var ErrNoPublishedRelease = errors.New("仓库暂无已发布的 Release")

// ProgressReport 描述多线程下载过程中的实时进度快照。
type ProgressReport struct {
	Downloaded  int64
	Total       int64
	BytesPerSec float64
	Threads     int // 实际并发工作线程数
}

// ProbeResult 表示代理与 GitHub API 连通性探测结果。
type ProbeResult struct {
	Reachable     bool
	Latency       time.Duration
	RateRemaining int
	ErrMessage    string
}

// ReleaseAsset 对应 GitHub Release 中的单个附件元数据。
type ReleaseAsset struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	URL                string `json:"url"`                  // GitHub API 资源地址（支持 Accept: application/octet-stream）
	BrowserDownloadURL string `json:"browser_download_url"` // 浏览器下载直链
	Size               int64  `json:"size"`                 // -1 表示网页回退未提供准确大小，0 表示空附件
	Digest             string `json:"digest"`               // 如 "sha256:15b1c3..."
	ContentType        string `json:"content_type"`
}

// ReleaseInfo 对应 GitHub Releases API 返回的发布版本信息。
type ReleaseInfo struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	PublishedAt time.Time      `json:"published_at"`
	HTMLURL     string         `json:"html_url"`
	Assets      []ReleaseAsset `json:"assets"`
}

// NewHTTPClient 根据解析后的代理状态创建具有高并发连接池的 HTTP 客户端。
func NewHTTPClient(state proxy.State, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) { return state.ProxyForURL(req.URL) },
		DialContext: (&net.Dialer{
			Timeout:   12 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		MaxConnsPerHost:       32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   12 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}
}

// ProbeGitHub 探测当前网络/代理配置到 GitHub API 的实际连通性与延迟（/rate_limit 不消耗配额）。
func ProbeGitHub(ctx context.Context, state proxy.State) ProbeResult {
	client := NewHTTPClient(state, 8*time.Second)
	defer client.CloseIdleConnections()
	start := time.Now()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/rate_limit", nil)
	if err != nil {
		return ProbeResult{ErrMessage: err.Error()}
	}
	setGitHubHeaders(req, "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return ProbeResult{ErrMessage: simplifyNetErr(err)}
	}
	defer resp.Body.Close()
	latency := time.Since(start)

	var payload struct {
		Rate struct {
			Remaining int `json:"remaining"`
		} `json:"rate"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload)

	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return ProbeResult{
			Reachable:     true,
			Latency:       latency,
			RateRemaining: payload.Rate.Remaining,
		}
	}
	return ProbeResult{
		Reachable:  false,
		Latency:    latency,
		ErrMessage: fmt.Sprintf("HTTP %d", resp.StatusCode),
	}
}

// FetchLatestRelease 获取指定 owner/repo 的最新发布版本。
// 策略：
//  1. 优先查询 GitHub REST API (/releases/latest 及 /releases?per_page=5)；
//  2. 若共享代理节点触发 GitHub API 匿名配额限流 (HTTP 403/429) 或连接受阻，自动无缝回退至免配额的
//     GitHub Web 302 重定向 + expanded_assets 解析（完整保留 TagName、下载直链与 SHA-256 Digest）。
func FetchLatestRelease(ctx context.Context, client *http.Client, repo string) (*ReleaseInfo, error) {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" || !strings.Contains(repo, "/") {
		return nil, fmt.Errorf("无效的 GitHub 仓库标识: %q", repo)
	}

	latestURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
	rel, status, err := getReleaseJSON(ctx, client, latestURL)
	if err == nil && rel != nil {
		return rel, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// 两条查询路径都失败时，保留网页上的标签或附件错误，避免只显示 API 限流。
	fallback := func(apiErr error) (*ReleaseInfo, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		webRel, webErr := fetchLatestReleaseViaWeb(ctx, client, repo)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if webErr != nil {
			return nil, errors.Join(apiErr, fmt.Errorf("网页查询失败: %w", webErr))
		}
		return webRel, nil
	}
	if status == http.StatusForbidden || status == http.StatusTooManyRequests || status == 0 {
		return fallback(err)
	}
	// 只有明确没有正式 latest 时才检查兼容的预发布列表，不能用其他版本掩盖查询失败。
	if status != http.StatusNotFound {
		return nil, err
	}

	listURL := fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=5", repo)
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if reqErr != nil {
		return nil, reqErr
	}
	setGitHubHeaders(req, "application/vnd.github+json")

	resp, doErr := client.Do(req)
	if doErr != nil {
		return fallback(fmt.Errorf("请求 GitHub Releases 失败: %w", doErr))
	}
	defer resp.Body.Close()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("仓库 %s 不存在或尚未发布任何 Release", repo)
	}
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("查询仓库 %s Release 返回 HTTP %d", repo, resp.StatusCode)
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			return fallback(err)
		}
		return nil, err
	}

	var list []ReleaseInfo
	if err := decodeRelease(resp.Body, &list); err != nil {
		return nil, fmt.Errorf("解析 Release 列表失败: %w", err)
	}
	if list == nil {
		return nil, errors.New("Release 列表必须是 JSON 数组，不能是 null")
	}
	for i := range list {
		if !list[i].Draft {
			if strings.TrimSpace(list[i].TagName) == "" {
				return nil, errors.New("Release 列表条目缺少标签")
			}
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("仓库 %s: %w", repo, ErrNoPublishedRelease)
}

var (
	reExpandedRow    = regexp.MustCompile(`(?s)<li[^>]*class="[^"]*Box-row[^"]*"[^>]*>(.*?)</li>`)
	reAssetHref      = regexp.MustCompile(`href="(/[^"]+/releases/download/[^"]+)"`)
	reAssetDigestHex = regexp.MustCompile(`sha256:[0-9a-fA-F]{64}`)
)

// fetchLatestReleaseViaWeb 通过 GitHub Web 302 重定向与 expanded_assets 片段获取最新 Release（不消耗 REST API 配额）。
func fetchLatestReleaseViaWeb(ctx context.Context, baseClient *http.Client, repo string) (*ReleaseInfo, error) {
	noRedirectClient := *baseClient
	noRedirectClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}

	latestWebURL := fmt.Sprintf("https://github.com/%s/releases/latest", repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, latestWebURL, nil)
	if err != nil {
		return nil, err
	}
	setGitHubHeaders(req, "text/html")

	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return nil, err
	}
	_ = resp.Body.Close()

	location, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return nil, fmt.Errorf("仓库 %s 的最新 Release 重定向不可用", repo)
	}
	if location.Host != "" && (!strings.EqualFold(location.Host, "github.com") || location.Scheme != "https" || location.User != nil) {
		return nil, fmt.Errorf("仓库 %s 的 Release 重定向目标异常", repo)
	}
	owner, tag, ok := strings.Cut(location.Path, "/releases/tag/")
	if !ok || !strings.EqualFold(owner, "/"+repo) || tag == "" {
		return nil, fmt.Errorf("仓库 %s 尚未发布可用 Release", repo)
	}

	assetsURL := (&url.URL{Scheme: "https", Host: "github.com", Path: "/" + repo + "/releases/expanded_assets/" + tag}).String()
	aReq, err := http.NewRequestWithContext(ctx, http.MethodGet, assetsURL, nil)
	if err != nil {
		return nil, err
	}
	setGitHubHeaders(aReq, "text/html")

	aResp, err := baseClient.Do(aReq)
	if err != nil {
		return nil, err
	}
	defer aResp.Body.Close()
	if aResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("expanded_assets HTTP %d", aResp.StatusCode)
	}

	htmlBytes, err := readReleaseBody(aResp.Body, 1<<20)
	if err != nil {
		return nil, err
	}
	assets := parseExpandedAssetsHTML(string(htmlBytes), repo, tag)
	if len(assets) == 0 {
		return nil, fmt.Errorf("Release %s 未解析到可下载附件", tag)
	}

	return &ReleaseInfo{
		TagName: tag,
		Name:    tag,
		HTMLURL: (&url.URL{Scheme: "https", Host: "github.com", Path: "/" + repo + "/releases/tag/" + tag}).String(),
		Assets:  assets,
	}, nil
}

func parseExpandedAssetsHTML(document, repo, tag string) []ReleaseAsset {
	rows := reExpandedRow.FindAllStringSubmatch(document, -1)
	var assets []ReleaseAsset
	for _, row := range rows {
		block := row[1]
		hrefMatch := reAssetHref.FindStringSubmatch(block)
		if len(hrefMatch) < 2 {
			continue
		}
		// href 属于 HTML 属性；先还原实体，再处理 URL 自身的百分号编码。
		href := html.UnescapeString(hrefMatch[1])
		u, err := url.Parse(href)
		if err != nil || u.Host != "" || u.Scheme != "" {
			continue
		}
		owner, download, ok := strings.Cut(u.Path, "/releases/download/")
		name, matched := strings.CutPrefix(download, tag+"/")
		// URL.Path 已解码一次。标签自身可含斜线，剩余部分只能是单个附件名。
		if !ok || !strings.EqualFold(owner, "/"+repo) || !matched || name == "" || strings.ContainsAny(name, `/\`) {
			continue
		}
		digest := strings.ToLower(reAssetDigestHex.FindString(block))
		assets = append(assets, ReleaseAsset{
			Name:               name,
			Size:               -1,
			BrowserDownloadURL: "https://github.com" + href,
			Digest:             digest,
		})
	}
	return assets
}

func readReleaseBody(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("Release 元数据超过大小限制")
	}
	return body, nil
}

func decodeRelease(r io.Reader, target any) error {
	body, err := readReleaseBody(r, 2<<20)
	if err != nil {
		return err
	}
	return jsonv2.Unmarshal(body, target)
}

func getReleaseJSON(ctx context.Context, client *http.Client, endpoint string) (*ReleaseInfo, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	setGitHubHeaders(req, "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("连接 GitHub API 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("GitHub API 返回 HTTP %d", resp.StatusCode)
	}
	var info ReleaseInfo
	if err := decodeRelease(resp.Body, &info); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("解析 Release 元数据失败: %w", err)
	}
	if strings.TrimSpace(info.TagName) == "" || info.Draft {
		return nil, resp.StatusCode, errors.New("Release 元数据缺少公开版本标签")
	}
	return &info, resp.StatusCode, nil
}

// DownloadAsset 使用多线程 Range 分片并发下载 GitHub Release 附件至 destPath，并完成 SHA-256 校验。
func DownloadAsset(
	ctx context.Context,
	state proxy.State,
	threads int,
	asset ReleaseAsset,
	destPath string,
	onProgress func(ProgressReport),
) error {
	dlClient := NewHTTPClient(state, 0)
	defer dlClient.CloseIdleConnections()
	threads = normalizeThreads(threads)

	type candidate struct {
		url    string
		accept string
	}
	var candidates []candidate
	if asset.BrowserDownloadURL != "" {
		candidates = append(candidates, candidate{url: asset.BrowserDownloadURL, accept: "*/*"})
	}
	if asset.URL != "" && asset.URL != asset.BrowserDownloadURL {
		candidates = append(candidates, candidate{url: asset.URL, accept: "application/octet-stream"})
	}
	if len(candidates) == 0 {
		return errors.New("附件缺少可用的下载 URL")
	}

	expectedSHA, err := parseSHA256Digest(asset.Digest)
	if err != nil {
		return err
	}
	// 缺少摘要时无法验证不同响应是否来自同一版附件，整包使用一次响应。
	if expectedSHA == "" {
		threads = 1
	}
	var lastErr error

	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := downloadSmart(ctx, dlClient, cand.url, cand.accept, asset.Size, threads, expectedSHA, destPath, onProgress)
		if err == nil {
			return nil
		}
		if localFileError(err) {
			return fmt.Errorf("保存附件 %s 失败: %w", asset.Name, err)
		}
		lastErr = err
	}
	return fmt.Errorf("下载附件 %s 失败: %w", asset.Name, lastErr)
}

// DownloadURL 根据已知字节数选择单流或分片，并可选校验 SHA-256；knownSize 为 -1 表示未知。
func DownloadURL(
	ctx context.Context,
	client *http.Client,
	threads int,
	knownSize int64,
	rawURL string,
	expectedSHA256 string,
	destPath string,
	onProgress func(ProgressReport),
) error {
	expectedSHA, err := parseSHA256Digest(expectedSHA256)
	if err != nil {
		return err
	}
	threads = normalizeThreads(threads)
	accept := "*/*"
	if strings.HasPrefix(rawURL, "https://api.github.com/repos/") && strings.Contains(rawURL, "/contents/") {
		accept = "application/vnd.github.raw+json"
	}
	return downloadSmart(ctx, client, rawURL, accept, knownSize, threads, expectedSHA, destPath, onProgress)
}

type rangeChunk struct {
	start int64
	end   int64 // 闭区间 [start, end]
	total int64
}

// downloadSmart 先发起首字节 Range 探测以解析 CDN 最终重定向 URL 与分片支持情况：
// - 若支持 206 Partial Content 且体积足够，使用动态任务队列并发分片下载；
// - 已知小文件直接完整 GET；服务端忽略 Range 返回 200 时复用响应体。
func downloadSmart(
	ctx context.Context,
	client *http.Client,
	targetURL, accept string,
	knownSize int64,
	threads int,
	expectedSHA string,
	destPath string,
	onProgress func(ProgressReport),
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if knownSize < -1 {
		return fmt.Errorf("下载大小无效: %d", knownSize)
	}
	if knownSize >= 0 && knownSize < minMultipartSize {
		threads = 1
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	probeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	setGitHubHeaders(probeReq, accept)
	if threads > 1 && knownSize != 0 {
		probeReq.Header.Set("Range", "bytes=0-0")
	}

	resp, err := doDownloadRequest(client, probeReq, downloadIdleTimeout)
	if err != nil {
		return err
	}
	probing := probeReq.Header.Get("Range") != ""
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && probing && knownSize < 0 && strings.TrimSpace(resp.Header.Get("Content-Range")) == "bytes */0" {
		_ = resp.Body.Close()
		return downloadSmart(ctx, client, targetURL, accept, 0, 1, expectedSHA, destPath, onProgress)
	}

	// 场景 A：服务端返回 200 OK（未启用 Range 或单线程模式），直接复用该响应体写入完成下载
	if resp.StatusCode == http.StatusOK {
		defer resp.Body.Close()
		return saveFullResponse(ctx, resp, knownSize, expectedSHA, destPath, onProgress)
	}

	// 场景 B：服务端支持 206 Partial Content
	if resp.StatusCode == http.StatusPartialContent && probing {
		totalSize, err := validateRange(resp, rangeChunk{total: knownSize})
		if err != nil {
			_ = resp.Body.Close()
			return err
		}
		firstByte, readErr := io.ReadAll(io.LimitReader(resp.Body, 2))
		finalURL := targetURL
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if len(firstByte) != 1 {
			return fmt.Errorf("Range 探测应返回 1 字节，实际读取 %d 字节", len(firstByte))
		}

		// 探测未提供总大小或文件过小时，使用完整响应，仍须遵守清单大小。
		if totalSize < minMultipartSize {
			return downloadSingleWithRetry(ctx, client, finalURL, accept, max(knownSize, totalSize), expectedSHA, destPath, onProgress)
		}

		return downloadMultipart(ctx, client, finalURL, firstByte, totalSize, threads, expectedSHA, destPath, onProgress)
	}

	_ = resp.Body.Close()
	return fmt.Errorf("HTTP %d", resp.StatusCode)
}

func downloadMultipart(
	ctx context.Context,
	client *http.Client,
	finalCDNURL string,
	prefetched []byte,
	totalSize int64,
	threads int,
	expectedSHA string,
	destPath string,
	onProgress func(ProgressReport),
) error {
	out, err := os.CreateTemp(filepath.Dir(destPath), ".yagp-download-*.part")
	if err != nil {
		return err
	}
	tmpPath := out.Name()
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
		_ = os.Remove(tmpPath)
	}()

	if err := out.Truncate(totalSize); err != nil {
		return err
	}

	var startOffset int64
	if len(prefetched) > 0 {
		if _, err := out.WriteAt(prefetched, 0); err != nil {
			return err
		}
		startOffset = int64(len(prefetched))
	}

	chunks := buildChunks(startOffset, totalSize, threads)
	actualWorkers := threads
	if len(chunks) < actualWorkers {
		actualWorkers = len(chunks)
	}
	if actualWorkers < 1 {
		actualWorkers = 1
	}

	var downloaded atomic.Int64
	downloaded.Store(startOffset)
	startTime := time.Now()

	// 独立进度采样协程，避免多线程写锁争用
	stopTicker := make(chan struct{})
	var tickerWG sync.WaitGroup
	if onProgress != nil {
		tickerWG.Add(1)
		go func() {
			defer tickerWG.Done()
			ticker := time.NewTicker(80 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopTicker:
					cur := downloaded.Load()
					elapsed := time.Since(startTime).Seconds()
					var speed float64
					if elapsed > 0.02 {
						speed = float64(cur) / elapsed
					}
					onProgress(ProgressReport{
						Downloaded:  cur,
						Total:       totalSize,
						BytesPerSec: speed,
						Threads:     actualWorkers,
					})
					return
				case <-ticker.C:
					cur := downloaded.Load()
					elapsed := time.Since(startTime).Seconds()
					var speed float64
					if elapsed > 0.02 {
						speed = float64(cur) / elapsed
					}
					onProgress(ProgressReport{
						Downloaded:  cur,
						Total:       totalSize,
						BytesPerSec: speed,
						Threads:     actualWorkers,
					})
				}
			}
		}()
	}

	dlCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	chunkCh := make(chan rangeChunk, len(chunks))
	for _, ch := range chunks {
		chunkCh <- ch
	}
	close(chunkCh)

	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once

	for i := 0; i < actualWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64*1024)
			for ch := range chunkCh {
				if dlCtx.Err() != nil {
					return
				}
				if err := fetchChunkWithRetry(dlCtx, client, finalCDNURL, out, ch, buf, &downloaded); err != nil {
					errOnce.Do(func() {
						firstErr = err
						cancel()
					})
					return
				}
			}
		}()
	}

	wg.Wait()
	close(stopTicker)
	tickerWG.Wait()

	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	closed = true

	if expectedSHA != "" {
		if err := verifyFileSHA256(ctx, tmpPath, expectedSHA); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func fetchChunkWithRetry(
	ctx context.Context,
	client *http.Client,
	targetURL string,
	out *os.File,
	ch rangeChunk,
	buf []byte,
	downloaded *atomic.Int64,
) error {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		written, err := fetchChunkOnce(ctx, client, targetURL, out, ch, buf, downloaded)
		if err == nil {
			return nil
		}
		// 回滚本轮失败分片已计入的进度字节，确保重试后进度百分比精确不超 100%
		if written > 0 {
			downloaded.Add(-written)
		}
		lastErr = err
		if localFileError(err) || attempt == 3 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt*250) * time.Millisecond):
		}
	}
	return fmt.Errorf("分片 [%d-%d] 下载失败: %w", ch.start, ch.end, lastErr)
}

func fetchChunkOnce(
	ctx context.Context,
	client *http.Client,
	targetURL string,
	out *os.File,
	ch rangeChunk,
	buf []byte,
	downloaded *atomic.Int64,
) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	setGitHubHeaders(req, "*/*")
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", ch.start, ch.end))

	resp, err := doDownloadRequest(client, req, downloadIdleTimeout)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if _, err := validateRange(resp, ch); err != nil {
		return 0, err
	}

	expectedLen := ch.end - ch.start + 1
	var written int64
	offset := ch.start

	for written < expectedLen {
		toRead := len(buf)
		rem := expectedLen - written
		if int64(toRead) > rem {
			toRead = int(rem)
		}
		n, rerr := resp.Body.Read(buf[:toRead])
		if n > 0 {
			if _, werr := out.WriteAt(buf[:n], offset); werr != nil {
				return written, werr
			}
			offset += int64(n)
			written += int64(n)
			downloaded.Add(int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return written, rerr
		}
	}

	if written != expectedLen {
		return written, fmt.Errorf("分片长度不完整 (%d/%d)", written, expectedLen)
	}
	if n, err := io.ReadFull(resp.Body, buf[:1]); n != 0 {
		return written, errors.New("分片超出请求范围")
	} else if err != io.EOF {
		return written, err
	}
	return written, nil
}

func buildChunks(startOffset, totalSize int64, threads int) []rangeChunk {
	remaining := totalSize - startOffset
	if remaining <= 0 {
		return nil
	}

	// 将总任务切分为 threads*2 个适度粒度的动态工作块，快连接可自动窃取剩余分片
	targetCount := int64(threads * 2)
	if targetCount < 1 {
		targetCount = 1
	}
	chunkSize := remaining / targetCount
	if chunkSize < minChunkSize {
		chunkSize = minChunkSize
	}

	var chunks []rangeChunk
	for cur := startOffset; cur < totalSize; {
		next := cur + min(chunkSize, totalSize-cur)
		chunks = append(chunks, rangeChunk{start: cur, end: next - 1, total: totalSize})
		cur = next
	}
	return chunks
}

func downloadSingleWithRetry(
	ctx context.Context,
	client *http.Client,
	targetURL, accept string,
	knownSize int64,
	expectedSHA string,
	destPath string,
	onProgress func(ProgressReport),
) error {
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return err
		}
		setGitHubHeaders(req, accept)
		resp, err := doDownloadRequest(client, req, downloadIdleTimeout)
		if err != nil {
			lastErr = err
			continue
		}
		err = saveFullResponse(ctx, resp, knownSize, expectedSHA, destPath, onProgress)
		_ = resp.Body.Close()
		if err == nil || localFileError(err) {
			return err
		}
		lastErr = err
	}
	return lastErr
}

// 换线路无法解决本地磁盘、文件占用或权限错误，保留首次错误供用户诊断。
func localFileError(err error) bool {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	return errors.As(err, &pathErr) || errors.As(err, &linkErr)
}

func saveFullResponse(ctx context.Context, resp *http.Response, knownSize int64, expectedSHA, destPath string, onProgress func(ProgressReport)) error {
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Range") != "" {
		return fmt.Errorf("需要完整的 HTTP 200 响应，实际返回 HTTP %d", resp.StatusCode)
	}
	if knownSize >= 0 && resp.ContentLength >= 0 && knownSize != resp.ContentLength {
		return fmt.Errorf("下载大小不符，预期 %d 字节，响应声明 %d 字节", knownSize, resp.ContentLength)
	}
	return saveSingleStream(ctx, resp.Body, max(knownSize, resp.ContentLength), expectedSHA, destPath, onProgress)
}

func saveSingleStream(
	ctx context.Context,
	body io.Reader,
	total int64,
	expectedSHA string,
	destPath string,
	onProgress func(ProgressReport),
) error {
	out, err := os.CreateTemp(filepath.Dir(destPath), ".yagp-download-*.part")
	if err != nil {
		return err
	}
	tmpPath := out.Name()
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
		_ = os.Remove(tmpPath)
	}()

	hasher := sha256.New()
	writer := io.MultiWriter(out, hasher)

	buf := make([]byte, 64*1024)
	var downloaded int64
	startTime := time.Now()
	lastReport := time.Time{}
	lastBytes := int64(-1)
	report := func() {
		elapsed := time.Since(startTime).Seconds()
		var speed float64
		if elapsed > 0.02 {
			speed = float64(downloaded) / elapsed
		}
		onProgress(ProgressReport{Downloaded: downloaded, Total: total, BytesPerSec: speed, Threads: 1})
		lastReport, lastBytes = time.Now(), downloaded
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := body.Read(buf)
		if n > 0 {
			if total >= 0 && int64(n) > total-downloaded {
				return fmt.Errorf("下载超出预期大小 %d 字节", total)
			}
			if _, werr := writer.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if onProgress != nil && time.Since(lastReport) >= 80*time.Millisecond {
				report()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}

	if total >= 0 && downloaded != total {
		return fmt.Errorf("下载不完整，只收到 %d/%d 字节: %w", downloaded, total, io.ErrUnexpectedEOF)
	}
	if err := out.Close(); err != nil {
		return err
	}
	closed = true

	if expectedSHA != "" {
		actualSHA := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actualSHA, expectedSHA) {
			return fmt.Errorf("SHA-256 校验不匹配（期望 %s，实际 %s）", expectedSHA[:12], actualSHA[:12])
		}
	}
	if onProgress != nil && (lastBytes != downloaded || total < 0) {
		total = downloaded
		report()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func verifyFileSHA256(ctx context.Context, path, expectedSHA string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, downloadContextReader{ctx: ctx, source: f}); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, expectedSHA) {
		return fmt.Errorf("SHA-256 校验不匹配（期望 %s，实际 %s）", expectedSHA[:12], actual[:12])
	}
	return nil
}

// 摘要读取与网络下载使用同一取消信号，避免取消后仍遍历完整大文件。
type downloadContextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r downloadContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

// 首字节探测与后续分片均须匹配请求区间，不能只相信响应体长度。
func validateRange(resp *http.Response, ch rangeChunk) (int64, error) {
	if resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("期望 HTTP 206，实际返回 %d", resp.StatusCode)
	}
	header := resp.Header.Get("Content-Range")
	unit, value, _ := strings.Cut(strings.TrimSpace(header), " ")
	span, total, ok := strings.Cut(value, "/")
	if !ok || !strings.EqualFold(unit, "bytes") || span != fmt.Sprintf("%d-%d", ch.start, ch.end) || len(resp.Header.Values("Content-Range")) != 1 {
		return 0, fmt.Errorf("Content-Range 与请求区间 %d-%d 不符: %q", ch.start, ch.end, header)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != ch.end-ch.start+1 {
		return 0, fmt.Errorf("分片长度与请求区间不符: %d 字节", resp.ContentLength)
	}
	if total == "*" && ch.start == 0 && ch.end == 0 {
		return -1, nil
	}
	n, err := strconv.ParseUint(total, 10, 63)
	if err != nil || int64(n) <= ch.end || ch.total >= 0 && int64(n) != ch.total {
		return 0, fmt.Errorf("Content-Range 总大小无效或与预期不符: %q", header)
	}
	return int64(n), nil
}

func normalizeThreads(threads int) int {
	if threads <= 0 {
		return config.DefaultDownloadThreads
	}
	if threads > config.MaxDownloadThreads {
		return config.MaxDownloadThreads
	}
	return threads
}

func parseSHA256Digest(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimPrefix(s, "sha256:")
	if _, err := hex.DecodeString(s); len(s) != sha256.Size*2 || err != nil {
		return "", errors.New("下载摘要不是有效的 SHA-256")
	}
	return s, nil
}

func setGitHubHeaders(req *http.Request, accept string) {
	req.Header.Set("User-Agent", "Yet-Another-GTNH-Patcher/"+version.Version)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
}

func simplifyNetErr(err error) string {
	if err == nil {
		return ""
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "连接超时"
	}
	msg := err.Error()
	if idx := strings.LastIndex(msg, ": "); idx >= 0 && idx+2 < len(msg) {
		return msg[idx+2:]
	}
	return msg
}
