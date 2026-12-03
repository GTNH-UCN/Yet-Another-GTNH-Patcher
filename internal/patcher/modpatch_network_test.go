package patcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func gitPacket(body string) string { return fmt.Sprintf("%04x%s", len(body)+4, body) }

func gitAdvertisement(refs ...string) string {
	body := gitPacket("# service=git-upload-pack\n") + "0000"
	for _, ref := range refs {
		body += gitPacket(ref + "\n")
	}
	return body + "0000"
}

func patchMetadataResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Request: req, Body: io.NopCloser(strings.NewReader(body))}
}

func TestMainRevisionRateLimitFallbackPinsAllFiles(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			mainSHA, headSHA := strings.Repeat("b", 40), strings.Repeat("a", 40)
			manifest := v2Check(map[string]string{"mods/nested/a + b.jar": "data"}, "").manifest
			manifestJSON, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var urls []string
			client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) {
				urls = append(urls, req.URL.String())
				switch len(urls) {
				case 1:
					if req.URL.String() != "https://api.github.com/repos/owner/repo/commits/main" {
						t.Fatalf("unexpected API request: %s", req.URL)
					}
					return patchMetadataResponse(req, status, "limited"), nil
				case 2:
					if req.URL.String() != "https://github.com/owner/repo.git/info/refs?service=git-upload-pack" || req.Header.Get("Accept") != "application/x-git-upload-pack-advertisement" {
						t.Fatalf("unexpected Git request: %s %v", req.URL, req.Header)
					}
					return patchMetadataResponse(req, 200, gitAdvertisement(headSHA+" HEAD\x00symref=HEAD:refs/heads/other", headSHA+" refs/heads/other", mainSHA+" refs/heads/main")), nil
				case 3:
					if req.URL.String() != patchRawURL("owner/repo", mainSHA, "manifest.json") {
						t.Fatalf("manifest is not pinned to main: %s", req.URL)
					}
					return patchMetadataResponse(req, 200, string(manifestJSON)), nil
				default:
					t.Fatalf("unexpected request: %s", req.URL)
					return nil, errors.New("unexpected request")
				}
			})}
			check, err := CheckModPatch(context.Background(), client, "owner/repo", "")
			if err != nil || !check.Ready || check.RemoteVersion != mainSHA || len(urls) != 3 {
				t.Fatalf("check=%+v err=%v requests=%v", check, err, urls)
			}
			for _, file := range check.manifest.Files {
				if file.URL != patchRawURL("owner/repo", mainSHA, file.Path) {
					t.Fatalf("file URL not pinned: %s", file.URL)
				}
			}
		})
	}
}

func TestMainRevisionOtherFailuresDoNotFallback(t *testing.T) {
	for _, status := range []int{0, 200, 404, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) {
				calls++
				if status == 0 {
					return nil, errors.New("offline")
				}
				return patchMetadataResponse(req, status, "invalid JSON"), nil
			})}
			if _, err := resolveMainRevision(context.Background(), client, "owner/repo"); err == nil || calls != 1 {
				t.Fatalf("unexpected fallback: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestGitAdvertisementRejectsAmbiguousOrMalformedMain(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for name, body := range map[string]string{
		"HEAD is not main": gitAdvertisement(sha + " HEAD\x00symref=HEAD:refs/heads/main"),
		"other branch":     gitAdvertisement(sha + " refs/heads/main-old"),
		"invalid SHA":      gitAdvertisement("main refs/heads/main"),
		"duplicate main":   gitAdvertisement(sha+" refs/heads/main", sha+" refs/heads/main"),
		"HTML response":    "<html>not git</html>",
		"invalid length":   "zzzz",
		"truncated packet": "0020short",
		"missing separator": gitPacket("# service=git-upload-pack\n") +
			gitPacket(sha+" refs/heads/main\n") + "0000",
		"missing terminator": strings.TrimSuffix(gitAdvertisement(sha+" refs/heads/main"), "0000"),
		"trailing data":      gitAdvertisement(sha+" refs/heads/main") + "junk",
		"server error":       gitAdvertisement("ERR repository unavailable"),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := mainFromGitAdvertisement([]byte(body)); err == nil || got != "" {
				t.Fatalf("invalid advertisement accepted: %s %v", got, err)
			}
		})
	}
}

func TestMainRevisionFallbackFailureAndCancellation(t *testing.T) {
	for _, kind := range []string{"http", "oversize", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					if kind == "cancel" {
						cancel()
					}
					return patchMetadataResponse(req, 429, "limited"), nil
				}
				if kind == "http" {
					return patchMetadataResponse(req, 503, "unavailable"), nil
				}
				return patchMetadataResponse(req, 200, strings.Repeat("x", (2<<20)+1)), nil
			})}
			_, err := resolveMainRevision(ctx, client, "owner/repo")
			if err == nil {
				t.Fatal("failure accepted")
			}
			if kind == "cancel" && (!errors.Is(err, context.Canceled) || calls != 1) {
				t.Fatalf("cancellation continued fallback: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestLocalCleanDistinguishesDifferencesAndErrors(t *testing.T) {
	for _, kind := range []string{"clean", "missing", "different", "invalid ignore", "unreadable target", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			check := v2Check(map[string]string{"mods/keep.jar": "keep", "config/test.cfg": "cfg"}, "")
			check.manifest.Directories = nil
			if kind != "missing" {
				writePatchTestFile(t, dir, "config/test.cfg", "cfg")
			}
			switch kind {
			case "different":
				writePatchTestFile(t, dir, "config/test.cfg", "other")
			case "invalid ignore":
				writePatchTestFile(t, dir, IgnorePath, "../outside.jar\n")
			case "unreadable target":
				// 将目标变为目录，模拟非内容差异的本地读取失败。
				if err := os.Remove(dir + "/config/test.cfg"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(dir+"/config/test.cfg", 0755); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if kind == "canceled" {
				cancel()
			}
			clean, err := isLocalModPatchClean(ctx, dir, check.manifest)
			wantErr := kind == "invalid ignore" || kind == "unreadable target" || kind == "canceled"
			if clean != (kind == "clean") || (err != nil) != wantErr {
				t.Fatalf("clean=%v error=%v", clean, err)
			}
			if kind == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation: %v", err)
			}
		})
	}
}

func TestCheckModPatchDoesNotSwallowLocalCancellation(t *testing.T) {
	dir := t.TempDir()
	sha := strings.Repeat("a", 40)
	if err := SaveState(dir, InstanceState{ModPatchRepo: "owner/repo", ModPatchVersion: sha}); err != nil {
		t.Fatal(err)
	}
	manifest := v2Check(map[string]string{"mods/a.jar": "a"}, "").manifest
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "api.github.com" {
			return patchMetadataResponse(req, 200, `{"sha":"`+sha+`"}`), nil
		}
		resp := patchMetadataResponse(req, 200, string(data))
		resp.Body = &cancelAfterRead{Reader: strings.NewReader(string(data)), cancel: cancel}
		return resp, nil
	})}
	check, err := CheckModPatch(ctx, client, "owner/repo", dir)
	if !errors.Is(err, context.Canceled) || check.UpToDate {
		t.Fatalf("canceled check was presented as a normal difference: %+v %v", check, err)
	}
}

type cancelAfterRead struct {
	io.Reader
	cancel context.CancelFunc
}

func (r *cancelAfterRead) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.cancel()
	return n, err
}
func (r *cancelAfterRead) Close() error { return nil }

func TestManifestTransportFailureIsNotAValidationFailure(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprint(canceled), func(t *testing.T) {
			client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "api.github.com" {
					return patchMetadataResponse(req, 200, `{"sha":"`+strings.Repeat("a", 40)+`"}`), nil
				}
				if canceled {
					return nil, context.Canceled
				}
				return patchMetadataResponse(req, 503, "unavailable"), nil
			})}
			check, err := CheckModPatch(context.Background(), client, "owner/repo", "")
			if err == nil || check.Ready || check.StatusNote != "" || !strings.Contains(err.Error(), "读取 main 清单失败") {
				t.Fatalf("transport failure misclassified: %+v %v", check, err)
			}
			if canceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation cause: %v", err)
			}
		})
	}
}
