package gamedir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveTargetLinksAndMissingChildren(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	mustMkdirAll(t, filepath.Join(root, "shared"))
	out := t.TempDir()
	for _, tc := range []struct{ name, target string }{
		{"relative", "shared"},
		{"absolute", filepath.Join(root, "shared")},
		{"outside", out},
		{"broken", filepath.Join(out, "missing")},
	} {
		if err := os.Symlink(tc.target, filepath.Join(root, tc.name)); err != nil {
			t.Skipf("symbolic links unavailable: %v", err)
		}
	}
	for _, name := range []string{"relative", "absolute"} {
		got, err := ResolveTarget(root, name+"/new/file.cfg", true)
		if err != nil || got != filepath.Join("shared", "new", "file.cfg") {
			t.Fatalf("internal link %s: %q %v", name, got, err)
		}
		got, err = ResolveTarget(root, name, false)
		if err != nil || got != name {
			t.Fatalf("unlink must address link itself: %q %v", got, err)
		}
	}
	for _, name := range []string{"outside/file.cfg", "broken/file.cfg", "../escape"} {
		if _, err := ResolveTarget(root, name, true); err == nil {
			t.Fatalf("outside or broken target accepted: %s", name)
		}
	}
}

func TestResolveTargetRejectsFileAsParent(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config"), []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, follow := range []bool{false, true} {
		if _, err := ResolveTarget(root, "config/sub/a.cfg", follow); err == nil {
			t.Fatal("普通文件不能作为安装父目录")
		}
	}
}

func TestIndependentGTNHLayoutLabel(t *testing.T) {
	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "config", "GregTech"))
	got := Validate(root)
	if !got.Valid || got.LayoutLabel != "独立游戏实例" {
		t.Fatalf("independent instance label: %+v", got)
	}
}

func TestValidateRejectsExternalModsLink(t *testing.T) {
	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "config", "GregTech"))
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "mods")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	if got := Validate(root); got.Valid {
		t.Fatalf("external mods directory accepted: %+v", got)
	}
}

func TestOuterLinkedResourcesDoNotHideValidInnerInstance(t *testing.T) {
	outer := filepath.Join(t.TempDir(), ".minecraft")
	inner := filepath.Join(outer, "versions", "GTNH-2.8.0")
	mustMkdirAll(t, filepath.Join(inner, "config", "GregTech"))
	mustMkdirAll(t, filepath.Join(inner, "mods"))
	if err := os.Symlink(t.TempDir(), filepath.Join(outer, "resourcepacks")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	got := Validate(outer)
	if got.Valid || got.Kind != KindLauncherOuter || len(got.Suggestions) != 1 || got.Suggestions[0] != inner {
		t.Fatalf("outer must suggest its independent child without allowing the outer target: %+v", got)
	}
	child := Validate(got.Suggestions[0])
	if !child.Valid || child.Kind != KindGTNHVerified {
		t.Fatalf("independent inner instance rejected: %+v", child)
	}
	// 当前目录成为实际实例后，仍须拒绝相同的越界资源链接。
	mustMkdirAll(t, filepath.Join(outer, "config", "GregTech"))
	mustMkdirAll(t, filepath.Join(outer, "mods"))
	if selected := Validate(outer); selected.Valid || selected.Kind != KindInvalid {
		t.Fatalf("actual instance external link was accepted: %+v", selected)
	}
}
