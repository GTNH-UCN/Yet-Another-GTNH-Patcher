package netclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

type protocolTransport func(*http.Request) (*http.Response, error)

func (f protocolTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func protocolResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: req}
}

func TestReleaseAbsenceRequiresSuccessfulEmptyList(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		absent bool
		tag    string
	}{
		{"empty", 200, `[]`, true, ""},
		{"prerelease", 200, `[{"tag_name":"v1-rc.1","prerelease":true}]`, false, "v1-rc.1"},
		{"missing repository", 404, `{}`, false, ""},
		{"invalid JSON", 200, `[`, false, ""},
		{"null is not empty list", 200, `null`, false, ""},
		{"missing tag", 200, `[{}]`, false, ""},
		{"server error", 500, `{}`, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/latest") {
					return protocolResponse(req, 404, ""), nil
				}
				return protocolResponse(req, tc.status, tc.body), nil
			})}
			rel, err := FetchLatestRelease(context.Background(), client, "owner/repo")
			if errors.Is(err, ErrNoPublishedRelease) != tc.absent {
				t.Fatalf("absence classification: %v", err)
			}
			if tc.tag != "" {
				if err != nil || rel.TagName != tc.tag {
					t.Fatalf("prerelease fallback: %+v %v", rel, err)
				}
			} else if err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestReleaseFailureDoesNotSelectAnotherVersion(t *testing.T) {
	for _, status := range []int{200, 403, 429, 500, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.RawQuery != "" {
					t.Fatal("failure must not fetch older list entry")
				}
				if req.URL.Host == "github.com" {
					return protocolResponse(req, 503, ""), nil
				}
				if status == 0 {
					return nil, errors.New("network unavailable")
				}
				return protocolResponse(req, status, "broken JSON"), nil
			})}
			if _, err := FetchLatestRelease(context.Background(), client, "owner/repo"); err == nil || errors.Is(err, ErrNoPublishedRelease) {
				t.Fatalf("wrong classification: %v", err)
			}
		})
	}
}

func TestReleaseCancellationDoesNotStartFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return protocolResponse(req, http.StatusForbidden, ""), nil
	})}
	_, err := FetchLatestRelease(ctx, client, "owner/repo")
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancellation started fallback: calls=%d err=%v", calls, err)
	}
}

func TestReleaseRejectsMissingTagInsteadOfBranchFallback(t *testing.T) {
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		return protocolResponse(req, 200, `{}`), nil
	})}
	if _, err := FetchLatestRelease(context.Background(), client, "owner/repo"); err == nil || errors.Is(err, ErrNoPublishedRelease) {
		t.Fatalf("malformed metadata treated as no Release: %v", err)
	}
}

func TestWebReleasePreservesTagPathAndUnknownSize(t *testing.T) {
	for _, tag := range []string{"release/1.0", "v1.0#fix", "v1.0%fix", "汉化/新版"} {
		t.Run(tag, func(t *testing.T) {
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "api.github.com" {
					return protocolResponse(req, 403, ""), nil
				}
				if req.Method == http.MethodHead {
					resp := protocolResponse(req, 302, "")
					resp.Header.Set("Location", (&url.URL{Scheme: "https", Host: "github.com", Path: "/owner/repo/releases/tag/" + tag}).String())
					return resp, nil
				}
				if req.URL.Path != "/owner/repo/releases/expanded_assets/"+tag || req.URL.Fragment != "" || req.URL.RawQuery != "" {
					t.Fatalf("incorrect tag URL: %s", req.URL)
				}
				return protocolResponse(req, 200, `<li class="Box-row"><a href="/owner/repo/releases/download/`+url.PathEscape(tag)+`/archive.zip">archive</a></li>`), nil
			})}
			rel, err := FetchLatestRelease(context.Background(), client, "owner/repo")
			if err != nil || rel.TagName != tag || len(rel.Assets) != 1 || rel.Assets[0].Size != -1 {
				t.Fatalf("web release: %+v %v", rel, err)
			}
		})
	}
}

func TestDownloadEmptyRangeFallbackPreservesAccept(t *testing.T) {
	for _, knownSize := range []int64{-1, 0} {
		calls := 0
		client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.Header.Get("Accept") != "application/vnd.github.raw+json" {
				t.Fatal("lost original Accept")
			}
			if req.Header.Get("Range") != "" {
				if knownSize == 0 {
					t.Fatal("known empty file sent Range")
				}
				resp := protocolResponse(req, 416, "")
				resp.Header.Set("Content-Range", "bytes */0")
				return resp, nil
			}
			return protocolResponse(req, 200, ""), nil
		})}
		dest := filepath.Join(t.TempDir(), "empty.cfg")
		if err := downloadSmart(context.Background(), client, "https://example.com/empty", "application/vnd.github.raw+json", knownSize, 8, "", dest, nil); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(dest)
		if err != nil || info.Size() != 0 || calls != map[int64]int{-1: 2, 0: 1}[knownSize] {
			t.Fatalf("empty file: info=%v calls=%d err=%v", info, calls, err)
		}
	}
}

func TestDownloadRejectsOtherRangeFailures(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		resp := protocolResponse(req, 416, "")
		resp.Header.Set("Content-Range", "bytes */123")
		return resp, nil
	})}
	dest := filepath.Join(t.TempDir(), "file")
	if err := DownloadURL(context.Background(), client, 8, -1, "https://example.com/file", "", dest, nil); err == nil || calls != 1 {
		t.Fatalf("unexpected success/retry: %v calls=%d", err, calls)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("failed download installed a file")
	}
}

func TestUnknownSizeStillUsesMultipart(t *testing.T) {
	payload := bytes.Repeat([]byte("abcd"), 256*1024)
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		var start, end int
		if _, err := fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
			t.Errorf("missing Range: %s", req.Header.Get("Range"))
			return nil, err
		}
		resp := protocolResponse(req, 206, string(payload[start:end+1]))
		resp.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		return resp, nil
	})}
	dest := filepath.Join(t.TempDir(), "file")
	if err := DownloadURL(context.Background(), client, 4, -1, "https://example.com/file", "", dest, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("multipart result differs: %v", err)
	}
}

func TestAssetBrowserCandidateBeforeAPI(t *testing.T) {
	for _, browserStatus := range []int{200, 503} {
		var hits []string
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits = append(hits, r.URL.Path)
			mu.Unlock()
			if r.URL.Path == "/browser" {
				w.WriteHeader(browserStatus)
			}
			_, _ = w.Write([]byte("content"))
		}))
		asset := ReleaseAsset{Name: "file", BrowserDownloadURL: srv.URL + "/browser", URL: srv.URL + "/api", Size: 7}
		err := DownloadAsset(context.Background(), proxy.State{}, 1, asset, filepath.Join(t.TempDir(), "file"), nil)
		srv.Close()
		mu.Lock()
		want := "/browser"
		if browserStatus != 200 {
			want += " /api"
		}
		if err != nil || strings.Join(hits, " ") != want {
			t.Fatalf("candidate order: %v %v", hits, err)
		}
		mu.Unlock()
	}
}

func TestWebReleaseDecodesHTMLAttributeEntitiesOnce(t *testing.T) {
	for _, tc := range []struct{ name, tag, href, wantURL, wantName string }{
		{"literal ampersand", "release&fix", "/owner/repo/releases/download/release&amp;fix/archive.zip", "https://github.com/owner/repo/releases/download/release&fix/archive.zip", "archive.zip"},
		{"percent encoded ampersand", "release&fix", "/owner/repo/releases/download/release%26fix/archive.zip", "https://github.com/owner/repo/releases/download/release%26fix/archive.zip", "archive.zip"},
		{"literal entity text", "release&amp;fix", "/owner/repo/releases/download/release&amp;amp;fix/archive.zip", "https://github.com/owner/repo/releases/download/release&amp;fix/archive.zip", "archive.zip"},
		{"asset filename entity", "v1", "/owner/repo/releases/download/v1/archive&amp;config.zip", "https://github.com/owner/repo/releases/download/v1/archive&config.zip", "archive&config.zip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "api.github.com" {
					return protocolResponse(req, 403, ""), nil
				}
				if req.Method == http.MethodHead {
					resp := protocolResponse(req, 302, "")
					resp.Header.Set("Location", (&url.URL{Scheme: "https", Host: "github.com", Path: "/owner/repo/releases/tag/" + tc.tag}).String())
					return resp, nil
				}
				if req.URL.Path != "/owner/repo/releases/expanded_assets/"+tc.tag || req.URL.RawQuery != "" {
					t.Fatalf("tag changed before asset lookup: %s", req.URL)
				}
				return protocolResponse(req, 200, `<li class="Box-row"><a href="`+tc.href+`">archive</a></li>`), nil
			})}
			release, err := FetchLatestRelease(context.Background(), client, "owner/repo")
			if err != nil {
				t.Fatal(err)
			}
			if release.TagName != tc.tag || len(release.Assets) != 1 || release.Assets[0].BrowserDownloadURL != tc.wantURL || release.Assets[0].Name != tc.wantName {
				t.Fatalf("HTML/URL escaping mixed: %+v", release)
			}
		})
	}
}
