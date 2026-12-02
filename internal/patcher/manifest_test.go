package patcher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
)

func validTestManifest() PatchManifest {
	return PatchManifest{Version: "build-3-1", Files: []PatchManifestFile{{
		Path: "mods/ysmu-3.1__yagp__.jar", SHA256: shaHex([]byte("mod")), Size: 3,
		URL: "https://github.com/owner/repo/releases/download/build-3-1/file-ab.bin",
	}}}
}

func TestValidateReleaseManifestRejectsUnsafeAndIncompleteData(t *testing.T) {
	for name, mutate := range map[string]func(*PatchManifest){
		"empty version":   func(m *PatchManifest) { m.Version = " " },
		"empty files":     func(m *PatchManifest) { m.Files = nil },
		"absolute path":   func(m *PatchManifest) { m.Files[0].Path = "/mods/ysmu-3.1__yagp__.jar" },
		"traversal":       func(m *PatchManifest) { m.Files[0].Path = "config/../outside.cfg" },
		"alias":           func(m *PatchManifest) { m.Files[0].Path = "./mods/ysmu-3.1__yagp__.jar" },
		"backslash":       func(m *PatchManifest) { m.Files[0].Path = `mods\ysmu-3.1__yagp__.jar` },
		"unmanaged mod":   func(m *PatchManifest) { m.Files[0].Path = "mods/ysmu-3.1.jar" },
		"old prefix":      func(m *PatchManifest) { m.Files[0].Path = "mods/__yagp__ysmu-3.1.jar" },
		"nested mod":      func(m *PatchManifest) { m.Files[0].Path = "mods/nested/ysmu-3.1__yagp__.jar" },
		"outside payload": func(m *PatchManifest) { m.Files[0].Path = "saves/world.dat" },
		"missing sha":     func(m *PatchManifest) { m.Files[0].SHA256 = "" },
		"invalid hex":     func(m *PatchManifest) { m.Files[0].SHA256 = strings.Repeat("z", 64) },
		"negative size":   func(m *PatchManifest) { m.Files[0].Size = -1 },
		"missing size":    func(m *PatchManifest) { m.Files[0].Size = 0 },

		"file URL":        func(m *PatchManifest) { m.Files[0].URL = "file:///etc/passwd" },
		"relative URL":    func(m *PatchManifest) { m.Files[0].URL = "/download/file.bin" },
		"URL credentials": func(m *PatchManifest) { m.Files[0].URL = "https://user:pass@example.com/file" },
		"duplicate":       func(m *PatchManifest) { m.Files = append(m.Files, m.Files[0]) },
		"case collision": func(m *PatchManifest) {
			other := m.Files[0]
			other.Path = "config/Test.cfg"
			m.Files = append(m.Files, other)
			other.Path = "config/test.cfg"
			m.Files = append(m.Files, other)
		},
		"file parent collision": func(m *PatchManifest) {
			other := m.Files[0]
			other.Path = "config/test"
			m.Files = append(m.Files, other)
			other.Path = "config/test/file.cfg"
			m.Files = append(m.Files, other)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := validTestManifest()
			mutate(&m)
			if err := validateReleaseManifest(&m); err == nil {
				t.Fatal("unsafe or incomplete manifest accepted")
			}
		})
	}
	m := validTestManifest()
	if err := validateReleaseManifest(&m); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	empty := m.Files[0]
	empty.Path, empty.Size, empty.SHA256 = "config/empty.cfg", 0, shaHex(nil)
	m.Files = append(m.Files, empty)
	if err := validateReleaseManifest(&m); err != nil {
		t.Fatalf("valid empty config rejected: %v", err)
	}
}

func TestReleaseManifestRejectsWindowsPathAliases(t *testing.T) {
	for _, name := range []string{"test.", "test ", "NUL.cfg", "com1.log", "LPT9", "COM¹.cfg", "lpt².log", "test?.cfg", "bad\x00.cfg"} {
		t.Run(name, func(t *testing.T) {
			m := validTestManifest()
			entry := m.Files[0]
			entry.Path = "config/" + name
			m.Files = append(m.Files, entry)
			if err := validateReleaseManifest(&m); err == nil {
				t.Fatalf("Windows path alias accepted: %q", name)
			}
		})
	}
}

func releaseTestClient(t *testing.T, asset netclient.ReleaseAsset, extraAssets ...netclient.ReleaseAsset) (*http.Client, *atomic.Int32) {
	t.Helper()
	unexpected := &atomic.Int32{}
	body, err := json.Marshal(netclient.ReleaseInfo{TagName: "build-3-1", Assets: append([]netclient.ReleaseAsset{asset}, extraAssets...)})
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.github.com" && r.URL.Path == "/repos/owner/repo/releases/latest" {
			return migrationJSONResponse(string(body)), nil
		}
		if strings.Contains(r.URL.Host, "github.com") {
			unexpected.Add(1)
			return nil, fmt.Errorf("unexpected fallback: %s", r.URL.Path)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}, unexpected
}

func TestInvalidReleaseManifestDoesNotFallBackToArchiveOrBranch(t *testing.T) {
	for _, failure := range []string{"json", "empty", "checksum", "http"} {
		t.Run(failure, func(t *testing.T) {
			var archiveHits atomic.Int32
			body := `{"version":"build-3-1","files":[]}`
			if failure == "json" {
				body = `{"files":`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/patch.zip" {
					archiveHits.Add(1)
				}
				if failure == "http" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()
			asset := netclient.ReleaseAsset{Name: "manifest.json", BrowserDownloadURL: srv.URL + "/manifest.json"}
			if failure == "checksum" {
				asset.Digest = "sha256:" + shaHex([]byte("different"))
			}
			client, unexpected := releaseTestClient(t, asset, netclient.ReleaseAsset{Name: "patch.zip", BrowserDownloadURL: srv.URL + "/patch.zip"})
			check, checkErr := CheckModPatch(context.Background(), client, "owner/repo", "")
			if checkErr == nil || check.Ready || check.Mode != ModPatchManifest || !strings.Contains(check.StatusNote, "清单不可用") || unexpected.Load() != 0 || archiveHits.Load() != 0 {
				t.Fatalf("invalid manifest must be explicit: %+v fallback=%d zip=%d", check, unexpected.Load(), archiveHits.Load())
			}
		})
	}
}

func TestManifestBrowserFirstWithAPIFallback(t *testing.T) {
	body, _ := json.Marshal(validTestManifest())
	var browser, api atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/browser" {
			browser.Add(1)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		api.Add(1)
		if r.Header.Get("Accept") != "application/octet-stream" {
			t.Error("missing asset API Accept header")
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	m, err := fetchManifestAsset(context.Background(), srv.Client(), netclient.ReleaseAsset{
		BrowserDownloadURL: srv.URL + "/browser", URL: srv.URL + "/api", Digest: "sha256:" + shaHex(body),
	})
	if err != nil || m == nil || browser.Load() != 1 || api.Load() != 1 {
		t.Fatalf("fallback result: %+v %v", m, err)
	}
}

func TestManifestReadBoundsAndCancellation(t *testing.T) {
	for name, body := range map[string]string{
		"oversized":     strings.Repeat(" ", (4<<20)+1),
		"trailing JSON": `{"version":"test","files":[]} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }))
			defer srv.Close()
			if _, err := fetchManifestAsset(context.Background(), srv.Client(), netclient.ReleaseAsset{BrowserDownloadURL: srv.URL}); err == nil {
				t.Fatal("invalid manifest accepted")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
		t.Fatal("canceled manifest must not start a request")
		return nil, context.Canceled
	})}
	if _, err := fetchManifestAsset(ctx, client, netclient.ReleaseAsset{BrowserDownloadURL: "https://example.com/manifest.json"}); err != context.Canceled {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestReleaseSyncOnlyDownloadsChangedOrDamagedFiles(t *testing.T) {
	dir, _ := migrationGameDir(t)
	// 夹具来自补丁仓库的真实生成器，避免两端各自构造样例却未验证分发协议。
	fixture, err := os.ReadFile("testdata/release/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest PatchManifest
	if err := json.Unmarshal(fixture, &manifest); err != nil {
		t.Fatal(err)
	}
	if err := validateReleaseManifest(&manifest); err != nil {
		t.Fatal(err)
	}
	payloads := make(map[string][]byte)
	var modAsset string
	for _, entry := range manifest.Files {
		name := path.Base(entry.URL)
		if name != "file-"+shaHex([]byte(entry.Path))+".bin" {
			t.Fatalf("generator asset name does not match UTF-8 path: %s", name)
		}
		body, err := os.ReadFile(filepath.Join("testdata", "release", name))
		if err != nil {
			t.Fatal(err)
		}
		payloads["/"+name] = body
		if strings.HasPrefix(entry.Path, "mods/") {
			modAsset = "/" + name
		}
	}
	var modHits, configHits atomic.Int32
	var manifestBytes []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/manifest.json" {
			_, _ = w.Write(manifestBytes)
			return
		}
		if r.URL.Path == modAsset {
			modHits.Add(1)
		} else {
			configHits.Add(1)
		}
		_, _ = w.Write(payloads[r.URL.Path])
	}))
	defer srv.Close()
	// 只改下载地址指向本地测试服务，路径、摘要及大小保持生成器产物。
	for i := range manifest.Files {
		manifest.Files[i].URL = srv.URL + "/" + path.Base(manifest.Files[i].URL)
	}
	manifestBytes, _ = json.Marshal(manifest)
	client, _ := releaseTestClient(t, netclient.ReleaseAsset{Name: "manifest.json", BrowserDownloadURL: srv.URL + "/manifest.json", Digest: "sha256:" + shaHex(manifestBytes)})
	check, checkErr := CheckModPatch(context.Background(), client, "owner/repo", dir)
	if checkErr != nil || !check.Ready || check.Mode != ModPatchManifest {
		t.Fatalf("release not ready: %+v", check)
	}
	stats, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, dir, true, []string{"ysmu-3.1.jar"}, nil)
	if err != nil || stats.Updated != 2 || stats.LegacyRemoved != 1 || stats.Removed != 1 {
		t.Fatalf("initial sync: %+v %v", stats, err)
	}
	if modHits.Load() != 1 || configHits.Load() != 1 {
		t.Fatalf("initial downloads %d/%d", modHits.Load(), configHits.Load())
	}
	check, checkErr = CheckModPatch(context.Background(), client, "owner/repo", dir)
	if checkErr != nil || !check.UpToDate {
		t.Fatal("clean instance must be up to date")
	}
	stats, err = runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil, nil)
	if err != nil || stats.Unchanged != 2 || modHits.Load() != 1 || configHits.Load() != 1 {
		t.Fatalf("clean sync downloaded data: %+v %v", stats, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "test.cfg"), []byte("local damage"), 0o644); err != nil {
		t.Fatal(err)
	}
	check, checkErr = CheckModPatch(context.Background(), client, "owner/repo", dir)
	if checkErr != nil || check.UpToDate {
		t.Fatal("same release tag must still detect damaged local file")
	}
	stats, err = runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil, nil)
	if err != nil || stats.Updated != 1 || stats.Unchanged != 1 || modHits.Load() != 1 || configHits.Load() != 2 {
		t.Fatalf("single-file repair: %+v %v hits=%d/%d", stats, err, modHits.Load(), configHits.Load())
	}
}

func TestReleaseFileSizeMismatchPreservesOriginalFiles(t *testing.T) {
	dir, originals := migrationGameDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "mod") }))
	defer srv.Close()
	m := validTestManifest()
	m.Files[0].URL, m.Files[0].Size = srv.URL, 999
	check := ModPatchCheck{Mode: ModPatchManifest, Ready: true, manifest: &m}
	_, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, dir, true, []string{"ysmu-3.1.jar"}, nil)
	if err == nil || !strings.Contains(err.Error(), "大小不符") {
		t.Fatalf("size mismatch accepted: %v", err)
	}
	assertMigrationOriginals(t, dir, originals)
}

func TestReleaseSyncAcceptsEmptyConfigWithDefaultThreads(t *testing.T) {
	dir, _ := migrationGameDir(t)
	var emptyHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mod" {
			_, _ = io.WriteString(w, "mod")
			return
		}
		emptyHits.Add(1)
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes */0")
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Length", "0")
	}))
	defer srv.Close()
	m := validTestManifest()
	m.Files[0].URL = srv.URL + "/mod"
	m.Files = append(m.Files, PatchManifestFile{Path: "config/empty.cfg", SHA256: shaHex(nil), Size: 0, URL: srv.URL + "/empty"})
	check := ModPatchCheck{Mode: ModPatchManifest, Ready: true, manifest: &m}
	if _, err := runModPatchTest(context.Background(), migrationDirectProxy(), 8, check, dir, true, []string{"ysmu-3.1.jar"}, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "config", "empty.cfg"))
	if err != nil || info.Size() != 0 || emptyHits.Load() != 1 {
		t.Fatalf("empty configuration not installed: %v %v hits=%d", info, err, emptyHits.Load())
	}
}
