package patcher

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
)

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

func TestConfirmedLegacyAcceptsIndependentInternalReplacementLink(t *testing.T) {
	for _, name := range []string{"relative", "absolute", "absolute-parent-alias"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/ysmu-3.1.jar", "manual")
			writePatchTestFile(t, dir, "shared/managed.jar", "managed")
			target := "../shared/managed.jar"
			if name == "absolute" {
				target = filepath.Join(dir, "shared/managed.jar")
			} else if name == "absolute-parent-alias" {
				aliasDir := t.TempDir()
				createInstanceLink(t, aliasDir, "shared", filepath.Join(dir, "shared"))
				target = filepath.Join(aliasDir, "shared", "managed.jar")
			}
			createInstanceLink(t, dir, "mods/ysmu-4.0__yagp__.jar", target)
			// 清理另一个指向共享目标的旧链接应只移除该链接，不影响保留文件。
			createInstanceLink(t, dir, "mods/obsolete__yagp__.jar", target)
			check := migrationCheck([]PatchManifestFile{{Path: "mods/ysmu-4.0__yagp__.jar", GitSHA: migrationGitBlobHex("managed")}})
			p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			stats, err := ApplyPreparedModPatch(context.Background(), p, p.LegacyNames, nil, nil)
			if err != nil || stats.LegacyRemoved != 1 || stats.Removed != 1 {
				t.Fatalf("safe link apply=%+v %v", stats, err)
			}
			for _, rel := range []string{"mods/ysmu-3.1.jar", "mods/obsolete__yagp__.jar"} {
				if _, err := os.Lstat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
					t.Fatalf("expected deletion of %s: %v", rel, err)
				}
			}
			kept := filepath.Join(dir, "mods/ysmu-4.0__yagp__.jar")
			info, err := os.Lstat(kept)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatal("replacement link was not preserved")
			}
			body, err := os.ReadFile(kept)
			if err != nil || string(body) != "managed" {
				t.Fatalf("retained link lost target: %q %v", body, err)
			}
		})
	}
}

func TestPreparedRejectsRetainedLinkDependingOnDeletion(t *testing.T) {
	for _, kind := range []string{"managed-target", "managed-link-chain", "managed-parent-alias", "unmanaged-link-chain", "legacy-target", "legacy-link-chain"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "shared/managed.jar", "managed")
			removed := "old__yagp__.jar"
			kept := "new__yagp__.jar"
			if strings.HasPrefix(kind, "legacy") {
				removed = "ysmu-3.1.jar"
				kept = "ysmu-4.0__yagp__.jar"
			}
			if kind == "managed-link-chain" || kind == "managed-parent-alias" {
				createInstanceLink(t, dir, "mods/"+removed, "../shared/managed.jar")
			} else {
				writePatchTestFile(t, dir, "mods/"+removed, "managed")
			}
			target := removed
			if kind == "managed-parent-alias" {
				aliasDir := t.TempDir()
				createInstanceLink(t, aliasDir, "mods", filepath.Join(dir, "mods"))
				target = filepath.Join(aliasDir, "mods", removed)
			}
			if kind == "unmanaged-link-chain" || kind == "legacy-link-chain" {
				createInstanceLink(t, dir, "mods/intermediate.jar", removed)
				target = "intermediate.jar"
			}
			createInstanceLink(t, dir, "mods/"+kept, target)
			check := migrationCheck([]PatchManifestFile{{Path: "mods/" + kept, GitSHA: migrationGitBlobHex("managed")}})
			p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil)
			if p != nil {
				p.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "依赖待删除文件") || !strings.Contains(err.Error(), removed) {
				t.Fatalf("unsafe dependency accepted: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(dir, "mods", removed)); err != nil {
				t.Fatal("preflight removed a file")
			}
			body, err := os.ReadFile(filepath.Join(dir, "mods", kept))
			if err != nil || string(body) != "managed" {
				t.Fatalf("preflight damaged retained target: %q %v", body, err)
			}
			if _, err := os.Stat(filepath.Join(dir, StateFileName)); !os.IsNotExist(err) {
				t.Fatal("preflight wrote state")
			}
		})
	}
}

func TestConfirmedLegacyStillRejectsExternalReplacementLink(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/ysmu-3.1.jar", "manual")
	external := writePatchTestFile(t, t.TempDir(), "managed.jar", "external")
	createInstanceLink(t, dir, "mods/ysmu-4.0__yagp__.jar", external)
	removed, err := RemoveLegacyMods(context.Background(), dir, []string{"ysmu-3.1.jar"}, []string{"ysmu-4.0__yagp__.jar"})
	if err == nil || len(removed) != 0 {
		t.Fatalf("external replacement accepted: %v %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mods/ysmu-3.1.jar")); err != nil {
		t.Fatal("legacy removed on refused replacement")
	}
	body, err := os.ReadFile(external)
	if err != nil || string(body) != "external" {
		t.Fatal("external target changed")
	}
}

func TestPreparedCleanupKeepsCaseDistinctHardlink(t *testing.T) {
	dir := t.TempDir()
	upper := writePatchTestFile(t, dir, "mods/Foo__yagp__.jar", "managed")
	lower := filepath.Join(dir, "mods/foo__yagp__.jar")
	if err := os.Link(upper, lower); err != nil {
		t.Skipf("case-distinct hardlinks unavailable: %v", err)
	}
	check := migrationCheck([]PatchManifestFile{{Path: "mods/foo__yagp__.jar", GitSHA: migrationGitBlobHex("managed")}})
	p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, check, dir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	stats, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil)
	if err != nil || stats.Removed != 1 {
		t.Fatalf("hardlink cleanup=%+v %v", stats, err)
	}
	body, err := os.ReadFile(lower)
	if err != nil || string(body) != "managed" {
		t.Fatal("kept hardlink was lost")
	}
}

func TestPreparedArchiveRejectsDeletionDependencyBeforeWrites(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/old__yagp__.jar", "managed")
	writePatchTestFile(t, dir, "config/keep.cfg", "original")
	createInstanceLink(t, dir, "mods/new__yagp__.jar", "old__yagp__.jar")
	archive := filepath.Join(t.TempDir(), "patch.zip")
	createZip(t, archive, map[string]string{"mods/new__yagp__.jar": "managed", "config/keep.cfg": "changed"})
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
	if err == nil || !strings.Contains(err.Error(), "依赖待删除文件") {
		t.Fatalf("archive dependency accepted: %v", err)
	}
	original, _ := os.ReadFile(filepath.Join(dir, "config/keep.cfg"))
	if string(original) != "original" {
		t.Fatal("archive overwrote before dependency validation")
	}
	if _, err := os.Stat(filepath.Join(dir, "mods/old__yagp__.jar")); err != nil {
		t.Fatal("dependency removed")
	}
}
