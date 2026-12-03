package patcher

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type migrationRoundTripper func(*http.Request) (*http.Response, error)

func (f migrationRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestExtractArchiveFiltersDocsAndBlocksZipSlip(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "trans.zip")
	createZip(t, zipPath, map[string]string{
		"看我.md":                  "readme doc",
		"GTNH介绍.txt":             "intro doc",
		"GregTech_zh_CN.lang":    "lang=zh_CN",
		"config/txloader/a.lang": "hello=世界",
	})

	gameDir := filepath.Join(tmp, ".minecraft")
	stats, err := ExtractArchive(context.Background(), zipPath, gameDir, ExtractOptions{
		ExcludeRootDocs: true,
		IncrementalHash: true,
	})
	if err != nil {
		t.Fatalf("ExtractArchive failed: %v", err)
	}
	if stats.Added != 2 || stats.Skipped != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if _, err := os.Stat(filepath.Join(gameDir, "看我.md")); !os.IsNotExist(err) {
		t.Fatal("expected 看我.md to be excluded")
	}
	if _, err := os.Stat(filepath.Join(gameDir, "GregTech_zh_CN.lang")); err != nil {
		t.Fatal("expected GregTech_zh_CN.lang to be extracted")
	}

	// 验证恶意越界路径拦截
	evilZip := filepath.Join(tmp, "evil.zip")
	createZip(t, evilZip, map[string]string{
		"../../escape.txt": "pwn",
	})
	if _, err := ExtractArchive(context.Background(), evilZip, gameDir, ExtractOptions{}); err == nil {
		t.Fatal("expected ZipSlip traversal path to be rejected")
	}
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func createZip(t *testing.T, dest string, files map[string]string) {
	t.Helper()
	f, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func writePatchTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestArchiveMetadataPreflightAndWrapperPreservation(t *testing.T) {
	for _, test := range []struct{ name, path, want string }{{"ordinary", "local/a.cfg", "local/a.cfg"}, {"wrapped", "patch/config/a.cfg", "config/a.cfg"}, {"ordinary2", "serverutilities/a.cfg", "serverutilities/a.cfg"}} {
		t.Run(test.name, func(t *testing.T) {
			archive := filepath.Join(t.TempDir(), "patch.zip")
			createZip(t, archive, map[string]string{test.path: "payload"})
			dir := t.TempDir()
			if _, err := ExtractArchive(context.Background(), archive, dir, ExtractOptions{}); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(test.want)))
			if err != nil || string(got) != "payload" {
				t.Fatalf("expected %s: %q %v", test.want, got, err)
			}
		})
	}
	entries := []archiveEntry{{relPath: "config/test"}, {relPath: "config/test/file.cfg"}}
	if _, err := prepareArchiveEntries(entries, ExtractOptions{}); err == nil {
		t.Fatal("parent conflict accepted")
	}
	entries = []archiveEntry{{relPath: "config/Test.cfg"}, {relPath: "config/test.cfg"}}
	if _, err := prepareArchiveEntries(entries, ExtractOptions{}); err == nil {
		t.Fatal("case conflict accepted")
	}
}

func TestArchiveRespectsReadOnlyTargets(t *testing.T) {
	dir := t.TempDir()
	target := writePatchTestFile(t, dir, "config/locked.cfg", "original")
	if err := os.Chmod(target, 0444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(target, 0644) })
	archive := filepath.Join(t.TempDir(), "patch.zip")
	createZip(t, archive, map[string]string{"config/locked.cfg": "original"})
	stats, err := ExtractArchive(context.Background(), archive, dir, ExtractOptions{IncrementalHash: true})
	if err != nil || stats.Unchanged != 1 {
		t.Fatalf("unchanged readonly: %+v %v", stats, err)
	}
	createZip(t, archive, map[string]string{"config/locked.cfg": "changed", "config/new.cfg": "must not install"})
	if _, err := ExtractArchive(context.Background(), archive, dir, ExtractOptions{IncrementalHash: true}); err == nil || !strings.Contains(err.Error(), "locked.cfg") {
		t.Fatalf("readonly overwrite accepted: %v", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "original" {
		t.Fatal("readonly changed")
	}
	if _, err := os.Stat(filepath.Join(dir, "config/new.cfg")); !os.IsNotExist(err) {
		t.Fatal("preflight should stop all writes")
	}
}

func TestArchiveAllowsInternalLinksAndRejectsExternalLinks(t *testing.T) {
	for _, kind := range []string{"relative", "absolute", "file", "external"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "actual/value.cfg", "original")
			link := filepath.Join(dir, "config")
			target := "actual"
			rel := "config/value.cfg"
			switch kind {
			case "absolute":
				target = filepath.Join(dir, "actual")
			case "file":
				os.Mkdir(filepath.Join(dir, "config"), 0755)
				link = filepath.Join(dir, "config/value.cfg")
				target = filepath.Join(dir, "actual/value.cfg")
			case "external":
				target = t.TempDir()
				writePatchTestFile(t, target, "value.cfg", "external")
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			archive := filepath.Join(t.TempDir(), "translation.zip")
			createZip(t, archive, map[string]string{rel: "changed"})
			_, err := ExtractArchive(context.Background(), archive, dir, ExtractOptions{IncrementalHash: true})
			if kind == "external" {
				if err == nil {
					t.Fatal("external link accepted")
				}
				got, _ := os.ReadFile(filepath.Join(target, "value.cfg"))
				if string(got) != "external" {
					t.Fatal("external file changed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(filepath.Join(dir, "actual/value.cfg"))
			if string(got) != "changed" {
				t.Fatalf("internal target not updated: %q", got)
			}
			info, err := os.Lstat(link)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatal("internal link replaced")
			}
		})
	}
}

func TestTranslationDigestAndStateFailures(t *testing.T) {
	dir := t.TempDir()
	if err := SaveState(dir, InstanceState{TranslationTag: "build-3-1"}); err != nil {
		t.Fatal(err)
	}
	asset := netclient.ReleaseAsset{Name: "translation.zip", Digest: "sha256:" + shaHex([]byte("archive"))}
	client, _ := releaseTestClient(t, asset)
	check, err := CheckTranslation(context.Background(), client, "owner/repo", dir)
	if err != nil || check.UpToDate {
		t.Fatalf("missing local digest must not claim latest: %+v %v", check, err)
	}
	if err := SaveState(dir, InstanceState{TranslationTag: "build-3-1", TranslationDigest: asset.Digest}); err != nil {
		t.Fatal(err)
	}
	check, err = CheckTranslation(context.Background(), client, "owner/repo", dir)
	if err != nil || !check.UpToDate {
		t.Fatalf("matching digest not latest: %+v %v", check, err)
	}
	archive := filepath.Join(t.TempDir(), "translation.zip")
	createZip(t, archive, map[string]string{"config/lang.cfg": "translation"})
	body, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	statePath := filepath.Join(dir, StateFileName)
	t.Cleanup(func() { os.Chmod(statePath, 0644) })
	check = TranslationCheck{RemoteRelease: netclient.ReleaseInfo{TagName: "new"}, Asset: netclient.ReleaseAsset{Name: "translation.zip", BrowserDownloadURL: srv.URL, Size: int64(len(body))}}
	stats, err := InstallTranslation(context.Background(), migrationDirectProxy(), 1, check, dir, true, func(progress StageProgress) {
		if progress.Stage == "extract" && progress.Percent == 1 {
			if err := os.Chmod(statePath, 0444); err != nil {
				t.Fatal(err)
			}
		}
	})
	if err == nil || !strings.Contains(err.Error(), "保存汉化状态失败") || stats.Added != 1 {
		t.Fatalf("state save failure hidden: %+v %v", stats, err)
	}
	state, err := LoadState(dir)
	if err != nil || state.TranslationTag != "build-3-1" {
		t.Fatalf("failed state replacement changed original: %+v %v", state, err)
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

func createInstanceLink(t *testing.T, dir, rel, target string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
}

func migrationDirectProxy() proxy.State {
	return proxy.State{Mode: config.ProxyModeDirect}
}

func migrationJSONResponse(payload string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}
}
