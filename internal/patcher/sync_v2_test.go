package patcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func v2Check(files map[string]string, base string) ModPatchCheck {
	manifest := &PatchManifest{SchemaVersion: 2, Directories: []string{"mods/1.7.10"}}
	for rel, body := range files {
		manifest.Files = append(manifest.Files, PatchManifestFile{Path: rel, SHA256: shaHex([]byte(body)), Size: int64(len(body)), URL: base + "/" + rel})
	}
	return ModPatchCheck{Mode: ModPatchManifest, Repo: "owner/repo", RemoteVersion: strings.Repeat("a", 40), Ready: true, manifest: manifest}
}
func v2Prepare(t *testing.T, dir string, check ModPatchCheck) *PreparedModPatch {
	t.Helper()
	p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	return p
}
func assertBody(t *testing.T, dir, rel, want string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil || string(body) != want {
		t.Fatalf("%s=%q err=%v want=%q", rel, body, err, want)
	}
}

func TestV2ValidationScopesAndCollisions(t *testing.T) {
	good := v2Check(map[string]string{"mods/a.jar": "a", "mods/nested/data.txt": "data"}, "")
	if err := validateManifest(good.manifest); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"mods/../bad.jar", "mods/a\\b.jar", "/mods/a.jar", "mods/.yagcignore", "mods/.YAGCIGNORE/x",
		"mods/NUL.jar", "mods/NUL .jar", "mods/ConIn$", "mods/CONOUT$.jar", "mods/a.", "mods/a ",
		"mods/\xff.jar", "saves/level.dat", "journeymap/map", "schematics/a",
	} {
		t.Run(rel, func(t *testing.T) {
			m := v2Check(map[string]string{rel: "a"}, "").manifest
			if err := validateManifest(m); err == nil {
				t.Fatal("unsafe path accepted")
			}
		})
	}
	for _, name := range []string{"schema", "empty", "no mods", "size", "hash", "duplicate", "case", "parent", "directory conflict"} {
		t.Run(name, func(t *testing.T) {
			m := v2Check(map[string]string{"mods/a.jar": "a"}, "").manifest
			switch name {
			case "schema":
				m.SchemaVersion = 1
			case "empty":
				m.Files = nil
			case "no mods":
				m.Files[0].Path = "config/a"
			case "size":
				m.Files[0].Size = 0
			case "hash":
				m.Files[0].SHA256 = "bad"
			case "duplicate":
				m.Files = append(m.Files, m.Files[0])
			case "case":
				m.Files = append(m.Files, PatchManifestFile{Path: "mods/A.jar", SHA256: shaHex([]byte("a")), Size: 1})
			case "parent":
				m.Files[0].Path = "mods/1.7.10"
			case "directory conflict":
				m.Directories = append(m.Directories, "mods/a.jar")
			}
			if err := validateManifest(m); err == nil {
				t.Fatal("bad manifest accepted")
			}
		})
	}
}

func TestV2MainPinsManifestAndEveryDownload(t *testing.T) {
	sha := strings.Repeat("b", 40)
	var paths []string
	manifest := v2Check(map[string]string{"mods/子目录/a + b.jar": "a"}, "").manifest
	client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.String())
		switch req.URL.Path {
		case "/repos/owner/repo/commits/main":
			return migrationJSONResponse(`{"sha":"` + sha + `"}`), nil
		case "/owner/repo/" + sha + "/manifest.json":
			body, _ := json.Marshal(manifest)
			return migrationJSONResponse(string(body)), nil
		default:
			return nil, fmt.Errorf("unexpected request: %s", req.URL)
		}
	})}
	check, err := CheckModPatch(context.Background(), client, "owner/repo", "")
	if err != nil || !check.Ready || check.RemoteVersion != sha {
		t.Fatalf("check=%+v err=%v", check, err)
	}
	if len(paths) != 2 || strings.Contains(strings.Join(paths, " "), "releases") {
		t.Fatalf("requests=%v", paths)
	}
	want := "https://raw.githubusercontent.com/owner/repo/" + sha + "/mods/%E5%AD%90%E7%9B%AE%E5%BD%95/a%20+%20b.jar"
	if check.manifest.Files[0].URL != want {
		t.Fatalf("URL=%s want=%s", check.manifest.Files[0].URL, want)
	}
}

func TestV2MetadataFailsClosed(t *testing.T) {
	for _, body := range []string{`{"schema_version":1,"files":[]}`, `{"schema_version":2,"files":[]}`, `{"schema_version":2,"files":[{"path":"mods/a.jar","sha256":"` + shaHex([]byte("a")) + `","size":1,"url":"https://evil.example/a"}],"directories":[]}`, strings.Repeat("x", (4<<20)+1)} {
		hits := 0
		client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) {
			hits++
			if hits == 1 {
				return migrationJSONResponse(`{"sha":"` + strings.Repeat("a", 40) + `"}`), nil
			}
			return migrationJSONResponse(body), nil
		})}
		check, err := CheckModPatch(context.Background(), client, "owner/repo", "")
		if err == nil || check.Ready || hits != 2 {
			t.Fatalf("invalid accepted %+v %v hits=%d", check, err, hits)
		}
	}
	client := &http.Client{Transport: migrationRoundTripper(func(req *http.Request) (*http.Response, error) { return migrationJSONResponse(`{"sha":"main"}`), nil })}
	if _, err := CheckModPatch(context.Background(), client, "owner/repo", ""); err == nil {
		t.Fatal("non-SHA accepted")
	}
}

func TestV2SyncRecursiveUpgradeIgnoreBackupAndRepair(t *testing.T) {
	files := map[string]string{"mods/New-2.jar": "new", "mods/nested/lib.jar": "lib", "config/a.cfg": "configured", "mods/nested/empty.dat": ""}
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/Old-1.jar", "old")
	writePatchTestFile(t, dir, "mods/user/hud.jar", "hud")
	writePatchTestFile(t, dir, "config/a.cfg", "previous")
	p := v2Prepare(t, dir, v2Check(files, server.URL))
	if !reflect.DeepEqual(p.RemovalPaths, []string{"Old-1.jar", "user/hud.jar"}) {
		t.Fatalf("candidates=%v", p.RemovalPaths)
	}
	stats, err := ApplyPreparedModPatch(context.Background(), p, []string{"Old-1.jar"}, []string{"user/hud.jar"}, nil)
	if err != nil || stats.Added != 3 || stats.Updated != 1 || stats.Removed != 1 || stats.BackupPath == "" {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	for rel, body := range files {
		assertBody(t, dir, rel, body)
	}
	assertBody(t, dir, "mods/user/hud.jar", "hud")
	assertBody(t, dir, IgnorePath, "user/hud.jar\n")
	if _, err := os.Stat(filepath.Join(dir, "mods/Old-1.jar")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old remains")
	}
	assertBody(t, stats.BackupPath, "files/mods/Old-1.jar", "old")
	assertBody(t, stats.BackupPath, "files/config/a.cfg", "previous")
	var journal backupJournal
	data, err := os.ReadFile(filepath.Join(stats.BackupPath, "journal.json"))
	if err != nil || json.Unmarshal(data, &journal) != nil || journal.Status != "complete" {
		t.Fatalf("journal=%s %v", data, err)
	}
	info, err := os.Stat(filepath.Join(dir, "mods/1.7.10"))
	if err != nil || !info.IsDir() {
		t.Fatal("empty directory missing")
	}
	p2 := v2Prepare(t, dir, v2Check(files, server.URL))
	if len(p2.RemovalPaths) != 0 {
		t.Fatal("ignored repeated")
	}
	before := hits.Load()
	stats, err = ApplyPreparedModPatch(context.Background(), p2, nil, nil, nil)
	if err != nil || stats.Unchanged != 4 || hits.Load() != before || stats.BackupPath != "" {
		t.Fatalf("repeat=%+v err=%v", stats, err)
	}
	writePatchTestFile(t, dir, "mods/New-2.jar", "damaged")
	p3 := v2Prepare(t, dir, v2Check(files, server.URL))
	stats, err = ApplyPreparedModPatch(context.Background(), p3, nil, nil, nil)
	if err != nil || stats.Updated != 1 {
		t.Fatalf("repair=%+v err=%v", stats, err)
	}
	assertBody(t, dir, "mods/New-2.jar", "new")
}

func TestV2ApprovalsAndChangedFilesStopBeforeWrites(t *testing.T) {
	for _, kind := range []string{"partial", "duplicate", "new file", "modified file", "replaced file", "ignore edited", "target edited"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			old := writePatchTestFile(t, dir, "mods/old.jar", "old")
			p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
			deleted := []string{"old.jar"}
			switch kind {
			case "partial":
				deleted = nil
			case "duplicate":
				deleted = append(deleted, "old.jar")
			case "new file":
				writePatchTestFile(t, dir, "mods/new.jar", "new")
			case "modified file":
				writePatchTestFile(t, dir, "mods/old.jar", "changed")
			case "replaced file":
				if err := os.Rename(old, old+".moved"); err != nil {
					t.Fatal(err)
				}
				writePatchTestFile(t, dir, "mods/old.jar", "old")
			case "ignore edited":
				writePatchTestFile(t, dir, IgnorePath, "old.jar\n")
			case "target edited":
				writePatchTestFile(t, dir, "mods/keep.jar", "changed")
			}
			if _, err := ApplyPreparedModPatch(context.Background(), p, deleted, nil, nil); err == nil {
				t.Fatal("change accepted")
			}
			if _, err := os.Stat(old); err != nil {
				t.Fatal("old deleted")
			}
			if _, err := os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("state written")
			}
		})
	}
}

func TestV2FailedDownloadSizeHashAndCancelPreserveFiles(t *testing.T) {
	for _, kind := range []string{"http", "hash", "size", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "http" {
					http.Error(w, "failure", 500)
					return
				}
				fmt.Fprint(w, "new")
			}))
			defer server.Close()
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/old.jar", "old")
			writePatchTestFile(t, dir, "config/test.cfg", "original")
			check := v2Check(map[string]string{"mods/new.jar": "new", "config/test.cfg": "new"}, server.URL)
			if kind == "hash" {
				check.manifest.Files[0].SHA256 = shaHex([]byte("wrong"))
			}
			if kind == "size" {
				check.manifest.Files[0].Size = 4
			}
			p := v2Prepare(t, dir, check)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if kind == "cancel" {
				cancel()
			}
			if _, err := ApplyPreparedModPatch(ctx, p, p.RemovalPaths, nil, nil); err == nil {
				t.Fatal("failure accepted")
			}
			assertBody(t, dir, "mods/old.jar", "old")
			assertBody(t, dir, "config/test.cfg", "original")
			if _, err := os.Stat(filepath.Join(dir, IgnorePath)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("ignore written")
			}
		})
	}
}

func TestV2IgnoreValidationAndTargetPrecedence(t *testing.T) {
	for _, body := range []string{"../outside.jar\n", "*.jar\n", "nested\\file.jar\n", ".yagcignore\n", string([]byte{0xff})} {
		dir := t.TempDir()
		writePatchTestFile(t, dir, "mods/keep.jar", "keep")
		writePatchTestFile(t, dir, IgnorePath, body)
		if p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""), dir); err == nil {
			p.Close()
			t.Fatalf("bad ignore accepted %q", body)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "new") }))
	defer server.Close()
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "old")
	writePatchTestFile(t, dir, IgnorePath, "keep.jar\n")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "new"}, server.URL))
	stats, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil)
	if err != nil || stats.Updated != 1 {
		t.Fatalf("ignored target=%+v %v", stats, err)
	}
	assertBody(t, dir, "mods/keep.jar", "new")
}

func TestV2ReadonlyIgnoredExtraAllowed(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	old := writePatchTestFile(t, dir, "mods/user.jar", "user")
	if err := os.Chmod(old, 0444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(old, 0644) })
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	if _, err := ApplyPreparedModPatch(context.Background(), p, nil, []string{"user.jar"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestV2LinksBoundariesAndDependencies(t *testing.T) {
	for _, kind := range []string{"external", "protected", "cycle", "alias", "retained-depends", "ignored-depends", "safe", "safe-directory"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/old.jar", "old")
			writePatchTestFile(t, dir, "shared/value.jar", "keep")
			target := "../shared/value.jar"
			switch kind {
			case "external":
				outside := t.TempDir()
				writePatchTestFile(t, outside, "value.jar", "keep")
				target = filepath.Join(outside, "value.jar")
			case "protected":
				writePatchTestFile(t, dir, "saves/value.jar", "keep")
				target = "../saves/value.jar"
			case "retained-depends", "ignored-depends":
				target = "old.jar"
			}
			createInstanceLink(t, dir, "mods/keep.jar", target)
			if kind == "cycle" {
				createInstanceLink(t, dir, "mods/loop", ".")
			}
			if kind == "alias" {
				createInstanceLink(t, dir, "mods/one", "../shared")
				createInstanceLink(t, dir, "mods/two", "../shared")
			}
			files := map[string]string{"mods/keep.jar": "keep"}
			if kind == "safe-directory" {
				writePatchTestFile(t, dir, "nested-files/value.jar", "keep")
				createInstanceLink(t, dir, "mods/nested", "../nested-files")
				files["mods/nested/value.jar"] = "keep"
			}
			if kind == "retained-depends" {
				files["mods/keep.jar"] = "old"
			}
			if kind == "ignored-depends" {
				writePatchTestFile(t, dir, "mods/target.jar", "keep")
				files = map[string]string{"mods/target.jar": "keep"}
				writePatchTestFile(t, dir, IgnorePath, "keep.jar\n")
			}
			p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, v2Check(files, ""), dir)
			if kind == "external" || kind == "protected" || kind == "cycle" || kind == "alias" {
				if err == nil {
					p.Close()
					t.Fatal("unsafe link accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			_, err = ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
			if kind == "retained-depends" || kind == "ignored-depends" {
				if err == nil {
					t.Fatal("broken retained link accepted")
				}
				assertBody(t, dir, "mods/old.jar", "old")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertBody(t, dir, "mods/keep.jar", "keep")
		})
	}
}

func TestV2ChangedDuringInstallStopsCleanupAndKeepsJournal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "new") }))
	defer server.Close()
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/old.jar", "old")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/new.jar": "new"}, server.URL))
	stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, func(progress StageProgress) {
		if progress.Stage == "install" {
			writePatchTestFile(t, dir, "mods/arrived.jar", "user")
		}
	})
	if err == nil || stats.Added != 1 || stats.Removed != 0 || stats.BackupPath == "" {
		t.Fatalf("partial=%+v %v", stats, err)
	}
	assertBody(t, dir, "mods/old.jar", "old")
	assertBody(t, stats.BackupPath, "files/mods/old.jar", "old")
	body, e := os.ReadFile(filepath.Join(stats.BackupPath, "journal.json"))
	if e != nil || !strings.Contains(string(body), `"status": "failed"`) {
		t.Fatalf("journal=%s %v", body, e)
	}
}

func TestV2StateAndBackupDirectoryFailures(t *testing.T) {
	for _, kind := range []string{"state", "backup link"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			writePatchTestFile(t, dir, "mods/old.jar", "old")
			if kind == "state" {
				writePatchTestFile(t, dir, StateFileName, "invalid")
			}
			if kind == "backup link" {
				createInstanceLink(t, dir, ".yagp-backups", "mods")
			}
			p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""), dir)
			if kind == "state" {
				if err == nil {
					p.Close()
					t.Fatal("bad state accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			if _, err = ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil); err == nil {
				t.Fatal("backup alias accepted")
			}
			assertBody(t, dir, "mods/old.jar", "old")
		})
	}
}

func TestV2RejectsBackupAndManagementAliases(t *testing.T) {
	for _, target := range []string{".yagp-backups", ".yagp-state.json", "mods/.yagcignore"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			if target == ".yagp-backups" {
				writePatchTestFile(t, dir, ".yagp-backups/old/mod.jar", "backup")
			} else if target == StateFileName {
				writePatchTestFile(t, dir, target, "{}")
			} else {
				writePatchTestFile(t, dir, target, "")
			}
			createInstanceLink(t, dir, "mods/alias", filepath.Join(dir, filepath.FromSlash(target)))
			if p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""), dir); err == nil {
				p.Close()
				t.Fatal("management alias accepted")
			}
		})
	}
}

func TestV2DeletesLinkChainsBeforeTargets(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, "mods/A.jar", "old")
	createInstanceLink(t, dir, "mods/B.jar", "A.jar")
	createInstanceLink(t, dir, "mods/Z.jar", "B.jar")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
	if err != nil || stats.Removed != 3 {
		t.Fatalf("chain deletion=%+v %v", stats, err)
	}
	for _, name := range []string{"A.jar", "B.jar", "Z.jar"} {
		if _, err := os.Lstat(filepath.Join(dir, "mods", name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s remains: %v", name, err)
		}
		assertBody(t, stats.BackupPath, "files/mods/"+name, "old")
	}
}

func TestV2DeletionOrderingTraversesUnmanagedIntermediateLinks(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, "mods/A.jar", "old")
	createInstanceLink(t, dir, "shared/B.jar", "../mods/A.jar")
	createInstanceLink(t, dir, "mods/Z.jar", "../shared/B.jar")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
	if err != nil || stats.Removed != 2 {
		t.Fatalf("chain deletion=%+v %v", stats, err)
	}
}
func TestV2TranslationRefreshPreservesRemovalAuthorization(t *testing.T) {
	for _, mutateCandidate := range []bool{false, true} {
		t.Run(fmt.Sprint(mutateCandidate), func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			writePatchTestFile(t, dir, "mods/old.jar", "old")
			writePatchTestFile(t, dir, "config/lang.cfg", "before")
			check := v2Check(map[string]string{"mods/keep.jar": "keep", "config/lang.cfg": "translated"}, "")
			p := v2Prepare(t, dir, check)
			archive := filepath.Join(t.TempDir(), "translation.zip")
			createZip(t, archive, map[string]string{"config/lang.cfg": "translated"})
			if _, err := ExtractArchive(context.Background(), archive, dir, ExtractOptions{IncrementalHash: true}); err != nil {
				t.Fatal(err)
			}
			if mutateCandidate {
				writePatchTestFile(t, dir, "mods/old.jar", "user change")
			}
			err := RefreshPreparedAfterTranslation(context.Background(), p)
			if mutateCandidate {
				if err == nil {
					t.Fatal("candidate mutation accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
			if err != nil || stats.Removed != 1 || stats.Unchanged != 2 {
				t.Fatalf("post-translation=%+v %v", stats, err)
			}
		})
	}
}

func TestV2InstalledTargetUpdatesExtraAliasIdentity(t *testing.T) {
	for _, ignore := range []bool{false, true} {
		t.Run(fmt.Sprint(ignore), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "new") }))
			defer server.Close()
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/target.jar", "old")
			createInstanceLink(t, dir, "mods/alias.jar", "target.jar")
			p := v2Prepare(t, dir, v2Check(map[string]string{"mods/target.jar": "new"}, server.URL))
			deleted, ignored := []string{"alias.jar"}, []string(nil)
			if ignore {
				deleted, ignored = ignored, deleted
			}
			stats, err := ApplyPreparedModPatch(context.Background(), p, deleted, ignored, nil)
			if err != nil || stats.Updated != 1 {
				t.Fatalf("alias update=%+v %v", stats, err)
			}
			assertBody(t, dir, "mods/target.jar", "new")
			if ignore {
				assertBody(t, dir, "mods/alias.jar", "new")
			} else {
				if _, err := os.Lstat(filepath.Join(dir, "mods/alias.jar")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("alias remained")
				}
			}
		})
	}
}
func TestV2UnchangedFileLinkDoesNotDownload(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "shared/a.jar", "keep")
	createInstanceLink(t, dir, "mods/keep.jar", "../shared/a.jar")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, "http://invalid.invalid"))
	stats, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil)
	if err != nil || stats.Unchanged != 1 || stats.Added != 0 || stats.Updated != 0 {
		t.Fatalf("unchanged link=%+v %v", stats, err)
	}
}

func TestV2FinalVerificationCancellationDoesNotSaveSuccess(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := ApplyPreparedModPatch(ctx, p, nil, nil, func(progress StageProgress) {
		if progress.Stage == "verify" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("canceled validation saved success")
	}
}
func TestV2MissingSizeRejectedEvenForEmptyFile(t *testing.T) {
	var m PatchManifest
	if err := json.Unmarshal([]byte(`{"schema_version":2,"files":[{"path":"mods/a.jar","sha256":"`+shaHex(nil)+`"}],"directories":[]}`), &m); err == nil {
		t.Fatal("missing size accepted")
	}
}

func TestV2StateLinkCannotOverwritePayloadAfterVerification(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, "mods/data.json", "{}")
	createInstanceLink(t, dir, StateFileName, "mods/data.json")
	if _, err := LoadState(dir); err == nil {
		t.Fatal("state link accepted for read")
	}
	if err := SaveState(dir, InstanceState{ModPatchVersion: "changed"}); err == nil {
		t.Fatal("state link accepted for write")
	}
	if p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, v2Check(map[string]string{"mods/keep.jar": "keep", "mods/data.json": "{}"}, ""), dir); err == nil {
		p.Close()
		t.Fatal("state link accepted for prepare")
	}
	assertBody(t, dir, "mods/data.json", "{}")
}
func TestV2StateLinkIntroducedBeforeSaveFailsClosed(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, "mods/data.json", "{}")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep", "mods/data.json": "{}"}, ""))
	_, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, func(progress StageProgress) {
		if progress.Stage == "verify" {
			createInstanceLink(t, dir, StateFileName, "mods/data.json")
		}
	})
	if err == nil {
		t.Fatal("late state link accepted")
	}
	assertBody(t, dir, "mods/data.json", "{}")
}

func TestFullSnapshotDoesNotMaintainFormerManagedList(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	for _, name := range []string{"Old-1.jar", "marked__yagp__.jar", "__yagp__legacy.jar"} {
		writePatchTestFile(t, dir, "mods/"+name, "old")
	}
	writePatchTestFile(t, dir, StateFileName, `{"translation_tag":"translation-v1","managed_mods":["keep.jar","marked__yagp__.jar","../../saves/level.dat"]}`)
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	want := []string{"Old-1.jar", "__yagp__legacy.jar", "marked__yagp__.jar"}
	if !reflect.DeepEqual(p.RemovalPaths, want) {
		t.Fatalf("旧名单或后缀影响完整清单候选: %v", p.RemovalPaths)
	}
	stats, err := ApplyPreparedModPatch(context.Background(), p, want, nil, nil)
	if err != nil || stats.Removed != len(want) {
		t.Fatalf("完整清单同步失败: %+v %v", stats, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, StateFileName))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if _, exists := state["managed_mods"]; exists {
		t.Fatal("成功状态仍在维护旧受管名单")
	}
	if string(state["translation_tag"]) != `"translation-v1"` {
		t.Fatal("移除旧名单丢失汉化状态")
	}
	assertBody(t, dir, "mods/keep.jar", "keep")
}
