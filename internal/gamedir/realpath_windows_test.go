package gamedir

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestJunctionResolutionAndBoundaries(t *testing.T) {
	root, err := ResolveExistingPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "shared")
	mustMkdirAll(t, filepath.Join(target, "nested"))
	if err := os.WriteFile(filepath.Join(target, "nested/value.jar"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	junction := func(link, target string) {
		t.Helper()
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("创建 Junction: %v: %s", err, out)
		}
	}
	junction(filepath.Join(root, "mods"), target)
	for _, rel := range []string{"mods", "mods/nested/value.jar", "mods/missing/file.jar"} {
		got, err := ResolveTarget(root, rel, true)
		want := filepath.Join("shared", rel[len("mods"):])
		if err != nil || got != want {
			t.Fatalf("%s: %q != %q: %v", rel, got, want, err)
		}
	}
	got, err := ResolveTarget(root, "mods", false)
	if err != nil || got != "mods" {
		t.Fatalf("最终 Junction 应保留: %q %v", got, err)
	}
	outside, err := ResolveExistingPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	junction(filepath.Join(root, "outside"), outside)
	if _, err := ResolveTarget(root, "outside/new.jar", true); err == nil {
		t.Fatal("外部 Junction 未被拒绝")
	}
	alias := filepath.Join(t.TempDir(), "instance")
	junction(alias, root)
	canonical, err := ResolveExistingPath(alias)
	if err != nil || canonical != root {
		t.Fatalf("实例根 Junction: %q != %q: %v", canonical, root, err)
	}
	if _, err := ResolveExistingPath(filepath.Join(root, "missing")); !os.IsNotExist(err) {
		t.Fatalf("丢失不存在错误语义: %v", err)
	}
	longTail := strings.Repeat("long-directory/", 24) + "value.jar"
	longTarget := filepath.Join(target, filepath.FromSlash(longTail))
	mustMkdirAll(t, filepath.Dir(longTarget))
	if err := os.WriteFile(longTarget, []byte("long"), 0644); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveTarget(root, "mods/"+longTail, true)
	if err != nil || got != filepath.Join("shared", filepath.FromSlash(longTail)) {
		t.Fatalf("Junction 下长路径解析失败: %q %v", got, err)
	}
}
