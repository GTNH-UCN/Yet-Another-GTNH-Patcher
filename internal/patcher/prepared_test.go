package patcher

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
)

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

func prepareConfigOnly(t *testing.T, dir string) *PreparedModPatch {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "config/keep.cfg")); os.IsNotExist(err) {
		writePatchTestFile(t, dir, "config/keep.cfg", "keep")
	}
	p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, migrationCheck([]PatchManifestFile{{Path: "config/keep.cfg", GitSHA: migrationGitBlobHex("keep")}}), dir, true, nil)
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

func TestPreparedZeroManagedRequiresExactConfirmation(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"old__yagp__.jar", "__yagp__old.jar", "ysmu-3.1.jar", "custom.jar"} {
		writePatchTestFile(t, dir, "mods/"+name, "original")
	}
	p := prepareConfigOnly(t, dir)
	if len(p.LegacyNames) != 0 || len(p.ClearManagedNames) != 2 {
		t.Fatalf("wrong confirmation: legacy=%v clear=%v", p.LegacyNames, p.ClearManagedNames)
	}
	if _, err := os.Stat(filepath.Join(dir, StateFileName)); !os.IsNotExist(err) {
		t.Fatal("prepare wrote state")
	}
	for _, approval := range [][]string{nil, p.ClearManagedNames[:1]} {
		if _, err := ApplyPreparedModPatch(context.Background(), p, nil, approval, nil); err == nil {
			t.Fatal("partial/unconfirmed deletion accepted")
		}
		for _, name := range p.ClearManagedNames {
			if _, err := os.Stat(filepath.Join(dir, "mods", name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 一键中的汉化状态写入发生在准备之后，补丁执行不能用旧状态覆盖它。
	if err := SaveState(dir, InstanceState{TranslationTag: "translation-after-prepare"}); err != nil {
		t.Fatal(err)
	}
	stats, err := ApplyPreparedModPatch(context.Background(), p, nil, p.ClearManagedNames, nil)
	if err != nil || stats.Removed != 2 {
		t.Fatalf("apply=%+v %v", stats, err)
	}
	for _, name := range []string{"ysmu-3.1.jar", "custom.jar"} {
		if _, err := os.Stat(filepath.Join(dir, "mods", name)); err != nil {
			t.Fatal(err)
		}
	}
	state, err := LoadState(dir)
	if err != nil || state.TranslationTag != "translation-after-prepare" || state.ModPatchVersion != "new-revision" {
		t.Fatalf("state=%+v %v", state, err)
	}
}

func TestPreparedRejectsChangedDeletionSetBeforeWrites(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/old__yagp__.jar", "old")
	p := prepareConfigOnly(t, dir)
	writePatchTestFile(t, dir, "mods/new__yagp__.jar", "new")
	if _, err := ApplyPreparedModPatch(context.Background(), p, nil, p.ClearManagedNames, nil); err == nil || !strings.Contains(err.Error(), "实例已变化") {
		t.Fatalf("unexpected apply error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mods/old__yagp__.jar")); err != nil {
		t.Fatal("original removed despite changed confirmation")
	}
	if _, err := os.Stat(filepath.Join(dir, StateFileName)); !os.IsNotExist(err) {
		t.Fatal("state written despite changed confirmation")
	}
}

func TestPreparedRechecksDeletionSetAfterInstall(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/old__yagp__.jar", "old")
	p := prepareConfigOnly(t, dir)
	// 通过归档应用进度模拟另一个进程在安装期间放入受管文件。
	p.check.Mode = ModPatchArchive
	p.archiveEntries = []archiveEntry{{relPath: "config/keep.cfg", open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("keep")), nil }}}
	_, err := ApplyPreparedModPatch(context.Background(), p, nil, p.ClearManagedNames, func(progress StageProgress) {
		if progress.Stage == "extract" {
			writePatchTestFile(t, dir, "mods/arrived__yagp__.jar", "new")
		}
	})
	if err == nil || !strings.Contains(err.Error(), "实例已变化") {
		t.Fatalf("unexpected apply error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mods/old__yagp__.jar")); err != nil {
		t.Fatal("old mod removed")
	}
}

func TestPatchPayloadScopesAndEmptyManagedManifest(t *testing.T) {
	for _, root := range []string{"config", "scripts", "resources", "resourcepacks", "shaderpacks"} {
		manifest := validTestManifest()
		manifest.Files[0].Path = root + "/test.dat"
		if err := validateReleaseManifest(&manifest); err != nil {
			t.Fatalf("%s rejected: %v", root, err)
		}
	}
	for _, root := range []string{"saves", "journeymap", "schematics"} {
		manifest := validTestManifest()
		manifest.Files[0].Path = root + "/test.dat"
		if err := validateReleaseManifest(&manifest); err == nil {
			t.Fatalf("%s accepted", root)
		}
	}
	if err := validatePatchPaths(nil); err == nil {
		t.Fatal("empty file snapshot accepted")
	}
}

func TestArchivePreparationSkipsNonPayloadAndPreflightsReplacement(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/ysmu-3.1.jar", "manual")
	writePatchTestFile(t, dir, "config/keep.cfg", "original")
	archive := filepath.Join(t.TempDir(), "patch.zip")
	createZip(t, archive, map[string]string{"config/keep.cfg": "changed", "mods/unrelated-1__yagp__.jar": "new mod", "saves/level.dat": "must skip"})
	body, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	check := ModPatchCheck{Mode: ModPatchArchive, Ready: true, Repo: "owner/repo", RemoteVersion: "v1", asset: &netclient.ReleaseAsset{Name: "patch.zip", BrowserDownloadURL: srv.URL, Size: int64(len(body))}}
	p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil)
	if p != nil {
		p.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "缺少远端受管替代") {
		t.Fatalf("missing replacement not rejected: %v", err)
	}
	original, _ := os.ReadFile(filepath.Join(dir, "config/keep.cfg"))
	if string(original) != "original" {
		t.Fatal("archive overwrote before replacement preflight")
	}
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
	if _, err := prepareArchiveEntries(entries, ExtractOptions{}, true); err == nil {
		t.Fatal("parent conflict accepted")
	}
	entries = []archiveEntry{{relPath: "config/Test.cfg"}, {relPath: "config/test.cfg"}}
	if _, err := prepareArchiveEntries(entries, ExtractOptions{}, true); err == nil {
		t.Fatal("case conflict accepted")
	}
	entries = []archiveEntry{{relPath: "saves/level.dat"}, {relPath: "config/keep.cfg"}}
	prepared, err := prepareArchiveEntries(entries, ExtractOptions{}, true)
	if err != nil || len(prepared) != 2 || !prepared[0].skipped || prepared[1].skipped {
		t.Fatalf("payload filtering=%+v %v", prepared, err)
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

func TestPreparedManifestReadOnlyAndStateFailures(t *testing.T) {
	dir := t.TempDir()
	target := writePatchTestFile(t, dir, "config/keep.cfg", "keep")
	if err := os.Chmod(target, 0444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(target, 0644) })
	p := prepareConfigOnly(t, dir)
	if _, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	bad := migrationCheck([]PatchManifestFile{{Path: "config/keep.cfg", GitSHA: migrationGitBlobHex("changed")}})
	if next, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, bad, dir, true, nil); err == nil {
		next.Close()
		t.Fatal("changed readonly accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, StateFileName), []byte("invalid json"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallTranslation(context.Background(), migrationDirectProxy(), 1, TranslationCheck{}, dir, true, nil); err == nil {
		t.Fatal("invalid state accepted")
	}
	got, _ := os.ReadFile(filepath.Join(dir, StateFileName))
	if string(got) != "invalid json" {
		t.Fatal("invalid state was overwritten")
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

func TestManagedCleanupDistinguishesCaseSensitiveHardlinks(t *testing.T) {
	dir := t.TempDir()
	upper := writePatchTestFile(t, dir, "mods/Foo__yagp__.jar", "mod")
	lower := filepath.Join(dir, "mods/foo__yagp__.jar")
	if err := os.Link(upper, lower); err != nil {
		t.Skipf("case-distinct hard links unavailable: %v", err)
	}
	removed, err := reconcileManagedModsTest(context.Background(), dir, []string{"foo__yagp__.jar"})
	if err != nil || len(removed) != 1 || removed[0] != "Foo__yagp__.jar" {
		t.Fatalf("cleanup=%v %v", removed, err)
	}
	if _, err := os.Stat(lower); err != nil {
		t.Fatal("kept file removed")
	}
}

func TestWindowsManagedCaseAliasIsPreserved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows filesystem case semantics")
	}
	dir := t.TempDir()
	target := writePatchTestFile(t, dir, "mods/Foo__yagp__.jar", "mod")
	check := migrationCheck([]PatchManifestFile{{Path: "mods/foo__yagp__.jar", GitSHA: migrationGitBlobHex("mod")}})
	p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	stats, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil)
	if err != nil || stats.Removed != 0 {
		t.Fatalf("alias cleanup=%+v %v", stats, err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("alias target deleted")
	}
}

func TestModPatchReleaseFailureNeverFallsBackToBranch(t *testing.T) {
	hits := 0
	client := &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
		hits++
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("unavailable")), Header: make(http.Header)}, nil
	})}
	check, err := CheckModPatch(context.Background(), client, "owner/repo", "")
	if err == nil || check.Ready || hits != 1 {
		t.Fatalf("release error fell back: %+v %v hits=%d", check, err, hits)
	}
}

func TestPreparedCloseAndCancellation(t *testing.T) {
	dir := t.TempDir()
	p := prepareConfigOnly(t, dir)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil); err == nil {
		t.Fatal("closed plan applied")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PrepareModPatch(ctx, migrationDirectProxy(), 1, migrationCheck(nil), dir, true, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
}

func TestPreparedArchiveAppliesOnlyConfirmedPayload(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/ysmu-3.1.jar", "manual")
	writePatchTestFile(t, dir, "config/keep.cfg", "original")
	archive := filepath.Join(t.TempDir(), "patch.zip")
	createZip(t, archive, map[string]string{"wrapper/config/keep.cfg": "changed", "wrapper/mods/ysmu-4.0__yagp__.jar": "new mod", "wrapper/saves/level.dat": "must skip"})
	body, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	check := ModPatchCheck{Mode: ModPatchArchive, Ready: true, Repo: "owner/repo", RemoteVersion: "v1", asset: &netclient.ReleaseAsset{Name: "patch.zip", BrowserDownloadURL: srv.URL, Size: int64(len(body))}}
	p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	temp := p.archiveTemp
	defer p.Close()
	if _, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil); err == nil {
		t.Fatal("archive applied without legacy confirmation")
	}
	original, _ := os.ReadFile(filepath.Join(dir, "config/keep.cfg"))
	if string(original) != "original" {
		t.Fatal("unconfirmed archive overwrote config")
	}
	stats, err := ApplyPreparedModPatch(context.Background(), p, p.LegacyNames, nil, nil)
	if err != nil || stats.Added != 1 || stats.Updated != 1 || stats.LegacyRemoved != 1 || stats.Skipped != 1 {
		t.Fatalf("archive apply=%+v %v", stats, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "saves")); !os.IsNotExist(err) {
		t.Fatal("archive wrote excluded saves")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Fatal("prepared archive temporary directory not released")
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

func TestPatchRejectsLinksIntoProtectedInstanceData(t *testing.T) {
	for _, targetRoot := range []string{"saves", "journeymap", "schematics", "shared-config"} {
		t.Run(targetRoot, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, targetRoot+"/test.cfg", "keep")
			if err := os.Symlink(targetRoot, filepath.Join(dir, "config")); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			check := migrationCheck([]PatchManifestFile{{Path: "config/test.cfg", GitSHA: migrationGitBlobHex("keep")}})
			p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil)
			if p != nil {
				defer p.Close()
			}
			if targetRoot == "shared-config" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "禁止修改") {
				t.Fatalf("protected target accepted: %v", err)
			}
		})
	}
}
