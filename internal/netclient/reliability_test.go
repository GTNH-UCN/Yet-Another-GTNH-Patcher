package netclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
)

func TestBadDownloadNeverReplacesDestination(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		size                       int64
		status                     int
		length                     int64
		body, contentRange, digest string
	}{
		{"declared length", 5, 200, 3, "abc", "", ""},
		{"early EOF", 5, 200, -1, "abc", "", ""},
		{"long stream", 2, 200, -1, "abc", "", ""},
		{"empty expected", 0, 200, -1, "abc", "", ""},
		{"unrequested range", 3, 206, 3, "abc", "bytes 0-2/3", ""},
		{"wrong probe offset", -1, 206, 1, "a", "bytes 1-1/3", ""},
		{"wrong probe length", -1, 206, -1, "ab", "bytes 0-0/3", ""},
		{"empty probe", -1, 206, -1, "", "bytes 0-0/3", ""},
		{"changed total", minMultipartSize, 206, 1, "a", "bytes 0-0/3", ""},
		{"known nonempty", minMultipartSize, 416, 0, "", "bytes */0", ""},
		{"invalid digest", 3, 200, 3, "abc", "", "sha256:abc"},
		{"interrupted", -1, 200, -1, "abc", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, "本地.zip")
			if err := os.WriteFile(dest, []byte("保留"), 0600); err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				resp := protocolResponse(req, tc.status, tc.body)
				resp.ContentLength = tc.length
				if tc.contentRange != "" {
					resp.Header.Set("Content-Range", tc.contentRange)
					if req.Header.Get("Range") == "" && tc.name != "unrequested range" {
						return protocolResponse(req, 200, "abc"), nil
					}
				}
				if tc.name == "interrupted" {
					resp.Body = io.NopCloser(io.MultiReader(strings.NewReader(tc.body), iotest.ErrReader(io.ErrUnexpectedEOF)))
				}
				return resp, nil
			})}
			err := DownloadURL(t.Context(), client, 2, tc.size, "https://example.test/archive.zip", tc.digest, dest, nil)
			if err == nil {
				t.Error("错误响应被接受")
			}
			data, readErr := os.ReadFile(dest)
			files, listErr := os.ReadDir(dir)
			if readErr != nil || string(data) != "保留" || listErr != nil || len(files) != 1 {
				t.Errorf("原文件或临时文件异常: %q %v %v %v", data, readErr, files, listErr)
			}
		})
	}
}

func TestPartialContentCannotBecomeFullDownload(t *testing.T) {
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		return protocolResponse(req, 206, "abc"), nil
	})}
	if err := downloadSingleWithRetry(t.Context(), client, "https://example.test/a", "*/*", 3, "", filepath.Join(t.TempDir(), "a"), nil); err == nil {
		t.Fatal("未请求分片时不应接受 206")
	}
}

func TestMismatchedChunkRejectedWithoutDigest(t *testing.T) {
	for _, kind := range []string{"offset", "total", "extra bytes", "missing header"} {
		t.Run(kind, func(t *testing.T) {
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				var start, end int
				if _, err := fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
					return nil, err
				}
				total := minMultipartSize
				body := strings.Repeat("a", end-start+1)
				if start > 0 {
					switch kind {
					case "offset":
						start--
						end--
					case "total":
						total++
					case "extra bytes":
						body += "!"
					case "missing header":
						return protocolResponse(req, 206, body), nil
					}
				}
				resp := protocolResponse(req, 206, body)
				resp.ContentLength = -1
				resp.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
				return resp, nil
			})}
			dest := filepath.Join(t.TempDir(), "asset")
			if err := DownloadURL(t.Context(), client, 2, minMultipartSize, "https://example.test/a", "", dest, nil); err == nil {
				t.Fatal("错误分片通过")
			}
			if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("错误分片留下了安装文件")
			}
		})
	}
}

func TestSingleStreamAlwaysReportsFinalSize(t *testing.T) {
	for _, n := range []int{0, 128 << 10} {
		var reports []ProgressReport
		err := saveSingleStream(t.Context(), strings.NewReader(strings.Repeat("a", n)), int64(n), "", filepath.Join(t.TempDir(), "file"), func(p ProgressReport) { reports = append(reports, p) })
		if err != nil || len(reports) == 0 || reports[len(reports)-1].Downloaded != int64(n) {
			t.Errorf("末次进度 %d: %+v %v", n, reports, err)
		}
	}
}

func TestLocalFileErrorStopsDownloadRetries(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		resp := protocolResponse(req, 200, "hello")
		resp.Body = io.NopCloser(iotest.ErrReader(&os.PathError{Op: "write", Path: "临时文件", Err: syscall.ENOSPC}))
		return resp, nil
	})}
	err := downloadSingleWithRetry(t.Context(), client, "https://example.test/a", "*/*", 5, "", filepath.Join(t.TempDir(), "a"), nil)
	if !errors.Is(err, syscall.ENOSPC) || calls != 1 {
		t.Errorf("本地 I/O 错误被重试: %v 次数 %d", err, calls)
	}
}

func TestDownloadErrorDoesNotExposeSignedURL(t *testing.T) {
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})}
	err := DownloadURL(t.Context(), client, 1, -1, "https://example.test/a?signature=private", "", filepath.Join(t.TempDir(), "a"), nil)
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "private") {
		t.Errorf("下载失败未保留超时原因或泄漏签名参数: %v", err)
	}
}

func TestWebFallbackRejectsMismatchedRelease(t *testing.T) {
	for _, href := range []string{"/owner/repo/releases/download/old/file.zip", "/other/repo/releases/download/new/file.zip", "/owner/repo/releases/download/new/other/file.zip"} {
		client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "api.github.com" {
				return protocolResponse(req, 403, ""), nil
			}
			if req.Method == http.MethodHead {
				resp := protocolResponse(req, 302, "")
				resp.Header.Set("Location", "https://github.com/owner/repo/releases/tag/new")
				return resp, nil
			}
			return protocolResponse(req, 200, `<li class="Box-row"><a href="`+href+`">file</a></li>`), nil
		})}
		if _, err := FetchLatestRelease(t.Context(), client, "owner/repo"); err == nil {
			t.Errorf("跨标签或仓库混用附件: %s", href)
		} else if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "Release new") {
			t.Errorf("应同时保留 API 与网页附件校验失败原因: %v", err)
		}
	}
}
