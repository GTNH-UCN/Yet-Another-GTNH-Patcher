package patcher

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestManagedModSuffixBoundary(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"mods/ysmu-3.1__yagp__.jar", true},
		{"mods/jmsync-build-5-main.1+32e22c89d4__yagp__.jar", true},
		{"mods/__yagp__ysmu-3.1.jar", false},
		{"mods/ysmu-3.1.jar__yagp__", false},
		{"mods/ysmu__yagp__-3.1.jar", false},
		{"mods/ysmu-3.1__yagp__.jar.disabled", false},
		{"mods/__yagp__.jar", false},
		{"mods/nested/ysmu-3.1__yagp__.jar", false},
		{`mods/ysmu\escape__yagp__.jar`, false},
		{"config/ysmu-3.1__yagp__.jar", false},
	} {
		name, ok := extractManagedModName(tc.path)
		if ok != tc.want || (ok && name != filepath.Base(tc.path)) {
			t.Errorf("extractManagedModName(%q) = %q, %v; want %v", tc.path, name, ok, tc.want)
		}
	}
}

func TestReconcileSuffixAndHistoricalPrefixWithoutTouchingOtherFiles(t *testing.T) {
	dir := t.TempDir()
	mods := filepath.Join(dir, "mods")
	if err := os.Mkdir(mods, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := []string{
		"ysmu-4.0__yagp__.jar", "ysmu-3.1.jar", "Player.jar", "__yagp__notes.txt",
		"__yagp__.jar", "ysmu-2.0__yagp__.jar.disabled", "ysmu__yagp__-1.0.jar",
		"jmsync-build-5-main.1+32e22c89d4.jar",
	}
	for _, name := range append(append([]string{}, keep...), "__yagp__ysmu-3.1.jar", "ysmu-2.0__yagp__.jar") {
		if err := os.WriteFile(filepath.Join(mods, name), []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(mods, "directory__yagp__.jar"), 0o755); err != nil {
		t.Fatal(err)
	}
	removed, err := reconcileManagedModsTest(context.Background(), dir, []string{"ysmu-4.0__yagp__.jar"})
	want := []string{"__yagp__ysmu-3.1.jar", "ysmu-2.0__yagp__.jar"}
	if err != nil || !reflect.DeepEqual(removed, want) {
		t.Fatalf("removed = %v, %v; want %v", removed, err, want)
	}
	for _, name := range append(keep, "directory__yagp__.jar") {
		if _, err := os.Stat(filepath.Join(mods, name)); err != nil {
			t.Errorf("unrelated or current file %s changed: %v", name, err)
		}
	}
}

func TestHistoricalPrefixPreventsCleanStatusUntilReconciled(t *testing.T) {
	dir := t.TempDir()
	mods := filepath.Join(dir, "mods")
	if err := os.Mkdir(mods, 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("managed content")
	for _, name := range []string{"ysmu-4.0__yagp__.jar", "__yagp__ysmu-3.1.jar"} {
		if err := os.WriteFile(filepath.Join(mods, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := &PatchManifest{Files: []PatchManifestFile{{Path: "mods/ysmu-4.0__yagp__.jar", SHA256: shaHex(content)}}}
	if isLocalModPatchClean(dir, manifest) {
		t.Fatal("old prefix must require cleanup even if suffix files already match")
	}
	if _, err := reconcileManagedModsTest(context.Background(), dir, []string{"ysmu-4.0__yagp__.jar"}); err != nil {
		t.Fatal(err)
	}
	if !isLocalModPatchClean(dir, manifest) {
		t.Fatal("suffix snapshot should be clean after old prefix cleanup")
	}
}
