package patcher

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

func TestMigrationSyncRequiresConfirmationBeforeChanges(t *testing.T) {
	gameDir, originals := migrationGameDir(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("new managed mod"))
	}))
	defer srv.Close()
	check := migrationCheck([]PatchManifestFile{{Path: "mods/ysmu-3.1__yagp__.jar", URL: srv.URL}})
	_, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, gameDir, true, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "尚未确认") {
		t.Fatalf("unconfirmed migration = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("unconfirmed migration must not start downloading")
	}
	assertMigrationOriginals(t, gameDir, originals)
}

func TestMigrationSyncVerifiesGitBlobsThenRemovesConfirmedLegacy(t *testing.T) {
	gameDir, _ := migrationGameDir(t)
	files := map[string]string{"/managed": "new managed mod", "/config": "new configuration"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, files[r.URL.Path])
	}))
	defer srv.Close()
	check := migrationCheck([]PatchManifestFile{
		{Path: "mods/ysmu-3.1__yagp__.jar", URL: srv.URL + "/managed", GitSHA: migrationGitBlobHex(files["/managed"])},
		{Path: "config/test.cfg", URL: srv.URL + "/config", GitSHA: migrationGitBlobHex(files["/config"])},
	})
	stats, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, gameDir, true, []string{"ysmu-3.1.jar"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.LegacyRemoved != 1 || stats.Updated != 2 || stats.Removed != 1 {
		t.Fatalf("unexpected migration stats: %+v", stats)
	}
	if _, err := os.Stat(filepath.Join(gameDir, "mods", "ysmu-3.1.jar")); !os.IsNotExist(err) {
		t.Fatalf("confirmed legacy remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gameDir, "mods", "__yagp__ysmu-3.1.jar")); !os.IsNotExist(err) {
		t.Fatalf("old prefix-managed mod remains after suffix sync: %v", err)
	}
	assertMigrationOriginals(t, gameDir, map[string]string{
		"mods/ysmu-3.1__yagp__.jar": files["/managed"],
		"config/test.cfg":           files["/config"],
		"mods/Custom.jar":           "unrelated custom mod",
		"mods/ysmu-3.2.jar":         "different version",
	})
	st, err := LoadState(gameDir)
	if err != nil || st.ModPatchVersion != check.RemoteVersion || st.ModPatchRepo != check.Repo || !reflect.DeepEqual(st.ManagedMods, []string{"ysmu-3.1__yagp__.jar"}) {
		t.Fatalf("successful migration state = %+v, %v", st, err)
	}
}

func TestMigrationSyncFailedDownloadsPreserveOriginals(t *testing.T) {
	for _, failure := range []string{"git blob mismatch", "sha256 mismatch", "later HTTP failure"} {
		t.Run(failure, func(t *testing.T) {
			gameDir, originals := migrationGameDir(t)
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.URL.Path == "/config" && failure == "later HTTP failure" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = io.WriteString(w, "downloaded content")
			}))
			defer srv.Close()
			entries := []PatchManifestFile{
				{Path: "mods/ysmu-3.1__yagp__.jar", URL: srv.URL + "/managed", GitSHA: migrationGitBlobHex("downloaded content")},
				{Path: "config/test.cfg", URL: srv.URL + "/config", GitSHA: migrationGitBlobHex("downloaded content")},
			}
			if failure == "git blob mismatch" {
				entries[1].GitSHA = migrationGitBlobHex("expected different content")
			} else if failure == "sha256 mismatch" {
				entries[1].SHA256 = shaHex([]byte("expected different content"))
			}
			_, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, migrationCheck(entries), gameDir, true, []string{"ysmu-3.1.jar"}, nil)
			if err == nil {
				t.Fatal("expected failed migration")
			}
			if hits.Load() < 2 {
				t.Fatal("expected the first staged download to succeed before the later failure")
			}
			assertMigrationOriginals(t, gameDir, originals)
			staged, err := filepath.Glob(filepath.Join(gameDir, ".yagp-modpatch-*"))
			if err != nil || len(staged) != 0 {
				t.Fatalf("staging files were not cleaned: %v, %v", staged, err)
			}
		})
	}
}

func TestMigrationSyncCanceledFromProgressKeepsLegacy(t *testing.T) {
	gameDir, originals := migrationGameDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "new managed mod")
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var canceled bool
	check := migrationCheck([]PatchManifestFile{{Path: "mods/ysmu-3.1__yagp__.jar", URL: srv.URL, GitSHA: migrationGitBlobHex("new managed mod")}})
	_, err := runModPatchTest(ctx, migrationDirectProxy(), 1, check, gameDir, true, []string{"ysmu-3.1.jar"}, func(p StageProgress) {
		if p.BytesDone > 0 {
			canceled = true
			cancel()
		}
	})
	if !canceled || !errors.Is(err, context.Canceled) {
		t.Fatalf("progress cancellation = %v, %v", canceled, err)
	}
	assertMigrationOriginals(t, gameDir, originals)
}

func TestMigrationSyncRejectsEntirelyEmptySnapshot(t *testing.T) {
	gameDir, originals := migrationGameDir(t)
	// 零受管集合允许经确认清理，但整个资源集合为空仍必须拒绝。
	check := migrationCheck(nil)
	_, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, gameDir, true, []string{"ysmu-3.1.jar"}, nil)
	if err == nil || !strings.Contains(err.Error(), "不包含任何文件") {
		t.Fatalf("missing replacement = %v", err)
	}
	assertMigrationOriginals(t, gameDir, originals)
}

func TestMigrationSyncRejectsMissingReplacementBeforeDownloads(t *testing.T) {
	gameDir, originals := migrationGameDir(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "new config")
	}))
	defer srv.Close()
	check := migrationCheck([]PatchManifestFile{{Path: "config/test.cfg", URL: srv.URL, GitSHA: migrationGitBlobHex("new config")}, {Path: "mods/another-1__yagp__.jar", URL: srv.URL, GitSHA: migrationGitBlobHex("other mod")}})
	_, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, gameDir, true, []string{"ysmu-3.1.jar"}, nil)
	if err == nil || !strings.Contains(err.Error(), "缺少远端受管替代文件") || hits.Load() != 0 {
		t.Fatalf("missing replacement must fail before download: hits=%d err=%v", hits.Load(), err)
	}
	assertMigrationOriginals(t, gameDir, originals)
}

func TestMigrationSyncUpgradesLegacyToNewManagedVersion(t *testing.T) {
	gameDir, _ := migrationGameDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "new managed version")
	}))
	defer srv.Close()
	check := migrationCheck([]PatchManifestFile{{Path: "mods/ysmu-4.0__yagp__.jar", URL: srv.URL, GitSHA: migrationGitBlobHex("new managed version")}})
	stats, err := runModPatchTest(context.Background(), migrationDirectProxy(), 1, check, gameDir, true, []string{"ysmu-3.1.jar"}, nil)
	if err != nil || stats.LegacyRemoved != 1 || stats.Removed != 2 {
		t.Fatalf("new-version migration = %+v, %v", stats, err)
	}
	for _, name := range []string{"ysmu-3.1.jar", "ysmu-3.1__yagp__.jar", "__yagp__ysmu-3.1.jar"} {
		if _, err := os.Stat(filepath.Join(gameDir, "mods", name)); !os.IsNotExist(err) {
			t.Fatalf("obsolete mod %s should be removed: %v", name, err)
		}
	}
	assertMigrationOriginals(t, gameDir, map[string]string{"mods/ysmu-4.0__yagp__.jar": "new managed version", "mods/ysmu-3.2.jar": "different version"})
}

func TestSyncCancellationAtCleanupStopsFurtherDeletesAndStateSave(t *testing.T) {
	gameDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(gameDir, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(gameDir, "mods", "old__yagp__.jar")
	if err := os.WriteFile(oldPath, []byte("old managed"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	os.MkdirAll(filepath.Join(gameDir, "config"), 0755)
	os.WriteFile(filepath.Join(gameDir, "config", "keep.cfg"), []byte("keep"), 0644)
	prepared, err := PrepareModPatch(ctx, migrationDirectProxy(), 1, migrationCheck([]PatchManifestFile{{Path: "config/keep.cfg", GitSHA: migrationGitBlobHex("keep")}}), gameDir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	_, err = ApplyPreparedModPatch(ctx, prepared, nil, prepared.ClearManagedNames, func(p StageProgress) {
		if p.Stage == "cleanup" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cleanup cancellation ignored: %v", err)
	}
	if _, err := os.Stat(oldPath); err != nil {
		t.Fatalf("cleanup must not remove mod after cancellation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gameDir, StateFileName)); !os.IsNotExist(err) {
		t.Fatal("canceled sync must not save success state")
	}
}

func TestHistoricalPrefixMigrationDoesNotRequireManualTakeover(t *testing.T) {
	for _, outcome := range []string{"success", "http failure", "hash mismatch", "cancel"} {
		t.Run(outcome, func(t *testing.T) {
			dir := t.TempDir()
			mods := filepath.Join(dir, "mods")
			if err := os.Mkdir(mods, 0o755); err != nil {
				t.Fatal(err)
			}
			oldPath := filepath.Join(mods, "__yagp__ysmu-3.1.jar")
			if err := os.WriteFile(oldPath, []byte("old prefix mod"), 0o644); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if outcome == "http failure" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = io.WriteString(w, "suffix mod")
			}))
			defer srv.Close()
			expected := migrationGitBlobHex("suffix mod")
			if outcome == "hash mismatch" {
				expected = migrationGitBlobHex("different bytes")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			check := migrationCheck([]PatchManifestFile{{Path: "mods/ysmu-3.1__yagp__.jar", URL: srv.URL, GitSHA: expected}})
			stats, err := runModPatchTest(ctx, migrationDirectProxy(), 1, check, dir, true, nil, func(p StageProgress) {
				if outcome == "cancel" && p.BytesDone > 0 {
					cancel()
				}
			})
			if outcome == "success" {
				if err != nil || stats.Added != 1 || stats.Removed != 1 || stats.LegacyRemoved != 0 {
					t.Fatalf("prefix migration = %+v, %v", stats, err)
				}
				if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
					t.Fatal("old prefix must be retired after suffix installation")
				}
				assertMigrationOriginals(t, dir, map[string]string{"mods/ysmu-3.1__yagp__.jar": "suffix mod"})
			} else {
				if err == nil {
					t.Fatalf("%s must stop migration", outcome)
				}
				assertMigrationOriginals(t, dir, map[string]string{"mods/__yagp__ysmu-3.1.jar": "old prefix mod"})
				if _, err := os.Stat(filepath.Join(mods, "ysmu-3.1__yagp__.jar")); !os.IsNotExist(err) {
					t.Fatal("failed download/verification must not install suffix mod")
				}
			}
		})
	}
}

func TestGitTreeManifestPinsAndEscapesRawURLs(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	const treeSHA = "fedcba9876543210fedcba9876543210fedcba98"
	client := &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" {
			t.Fatalf("unexpected host: %s", r.URL)
		}
		if r.URL.Path == "/repos/owner/repo/commits/HEAD" {
			return migrationJSONResponse(`{"sha":"` + revision + `","commit":{"tree":{"sha":"` + treeSHA + `"}}}`), nil
		}
		if r.URL.Path != "/repos/owner/repo/git/trees/"+treeSHA || r.URL.Query().Get("recursive") != "1" {
			t.Fatalf("unexpected tree request: %s", r.URL)
		}
		return migrationJSONResponse(`{"sha":"` + treeSHA + `","truncated":false,"tree":[
			{"path":"mods/ysmu-3.1__yagp__.jar","type":"blob","sha":"` + migrationGitBlobHex("mod contents") + `","size":12},
			{"path":"mods/__yagp__ysmu-3.1.jar","type":"blob","sha":"legacy-hash"},
			{"path":"mods/Custom.jar","type":"blob","sha":"custom-hash"},
			{"path":"config/中文 #.cfg","type":"blob","sha":"` + migrationGitBlobHex("config contents") + `","size":13},
			{"path":"README.md","type":"blob","sha":"docs-hash"},
			{"path":"config/subdir","type":"tree","sha":"subtree-hash"}
		]}`), nil
	})}
	manifest, gotRevision, err := fetchRepoTreeManifest(context.Background(), client, "owner/repo")
	if err != nil || gotRevision != revision || manifest == nil || manifest.Version != revision || len(manifest.Files) != 2 {
		t.Fatalf("tree manifest = %+v, %q, %v", manifest, gotRevision, err)
	}
	if manifest.Files[0].URL != "https://raw.githubusercontent.com/owner/repo/"+revision+"/mods/ysmu-3.1__yagp__.jar" {
		t.Fatalf("mod URL does not pin revision: %s", manifest.Files[0].URL)
	}
	wantConfigURL := "https://raw.githubusercontent.com/owner/repo/" + revision + "/config/%E4%B8%AD%E6%96%87%20%23.cfg"
	if manifest.Files[1].URL != wantConfigURL || manifest.Files[1].GitSHA != migrationGitBlobHex("config contents") {
		t.Fatalf("escaped config entry = %+v", manifest.Files[1])
	}
}

func TestGitTreeManifestRejectsMissingOrInvalidPayloadHash(t *testing.T) {
	for _, hash := range []string{"", "not-a-hash", strings.Repeat("g", 40)} {
		t.Run(fmt.Sprintf("hash_%s", hash), func(t *testing.T) {
			client := &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/repos/owner/repo/commits/HEAD" {
					return migrationJSONResponse(`{"sha":"commit-revision","commit":{"tree":{"sha":"revision"}}}`), nil
				}
				return migrationJSONResponse(`{"sha":"revision","tree":[{"path":"config/test.cfg","type":"blob","sha":"` + hash + `"}]}`), nil
			})}
			if _, _, err := fetchRepoTreeManifest(context.Background(), client, "owner/repo"); err == nil || !strings.Contains(err.Error(), "Git Blob SHA-1") {
				t.Fatalf("invalid payload hash accepted: hash=%q err=%v", hash, err)
			}
		})
	}
}

func TestGitTreeManifestValidatesOnlySelectedPayloads(t *testing.T) {
	for _, tc := range []struct {
		name      string
		path      string
		wantError bool
	}{
		{"ignored document", "docs/notes:en.txt", false},
		{"selected config", "config/notes:en.txt", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/repos/owner/repo/commits/HEAD" {
					return migrationJSONResponse(`{"sha":"commit-revision","commit":{"tree":{"sha":"revision"}}}`), nil
				}
				return migrationJSONResponse(`{"sha":"revision","tree":[{"path":"` + tc.path + `","type":"blob"},{"path":"config/keep.cfg","type":"blob","sha":"` + migrationGitBlobHex("keep") + `"}]}`), nil
			})}
			manifest, _, err := fetchRepoTreeManifest(context.Background(), client, "owner/repo")
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), tc.path) {
					t.Fatalf("invalid selected path accepted: %v", err)
				}
				return
			}
			if err != nil || manifest == nil || len(manifest.Files) != 1 || manifest.Files[0].Path != "config/keep.cfg" {
				t.Fatalf("ignored document blocks selected payload: manifest=%+v err=%v", manifest, err)
			}
		})
	}
}

func TestGitTreeManifestRejectsIncompleteTree(t *testing.T) {
	for _, payload := range []string{
		`{"sha":"revision","truncated":true,"tree":[{"path":"mods/x__yagp__.jar","type":"blob"}]}`,
		`{"sha":"","truncated":false,"tree":[]}`,
	} {
		client := &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/repos/owner/repo/commits/HEAD" {
				return migrationJSONResponse(`{"sha":"commit-revision","commit":{"tree":{"sha":"revision"}}}`), nil
			}
			return migrationJSONResponse(payload), nil
		})}
		if _, _, err := fetchRepoTreeManifest(context.Background(), client, "owner/repo"); err == nil {
			t.Fatalf("incomplete tree accepted: %s", payload)
		}
	}
}

func migrationGameDir(t *testing.T) (string, map[string]string) {
	t.Helper()
	gameDir := t.TempDir()
	originals := map[string]string{
		"mods/ysmu-3.1.jar":         "old manually installed mod",
		"mods/__yagp__ysmu-3.1.jar": "old prefix-managed mod",
		"mods/ysmu-3.1__yagp__.jar": "old managed mod",
		"mods/Custom.jar":           "unrelated custom mod",
		"mods/ysmu-3.2.jar":         "different version",
		"config/test.cfg":           "original configuration",
		StateFileName:               "{\"mod_patch_repo\":\"old/repo\",\"mod_patch_version\":\"old\"}\n",
	}
	for rel, content := range originals {
		p := filepath.Join(gameDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return gameDir, originals
}

func assertMigrationOriginals(t *testing.T, gameDir string, originals map[string]string) {
	t.Helper()
	for rel, want := range originals {
		got, err := os.ReadFile(filepath.Join(gameDir, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Errorf("file %s = %q, %v; want %q", rel, got, err, want)
		}
	}
}

func migrationCheck(entries []PatchManifestFile) ModPatchCheck {
	return ModPatchCheck{
		Mode: ModPatchGitTree, Repo: "GTNH-UCN/GTNH2026-Patch", RemoteVersion: "new-revision", Ready: true,
		manifest: &PatchManifest{Version: "new-revision", Files: entries},
	}
}

func migrationDirectProxy() proxy.State {
	return proxy.State{Mode: config.ProxyModeDirect}
}

func migrationGitBlobHex(content string) string {
	hash := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(content), content)))
	return hex.EncodeToString(hash[:])
}

type migrationRoundTripper func(*http.Request) (*http.Response, error)

func (f migrationRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func migrationJSONResponse(payload string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}
}
