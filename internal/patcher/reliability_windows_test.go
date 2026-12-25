package patcher

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsSharingViolationPreservesOldModAndAllowsRetry(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/新版本.jar", "new")
	old := writePatchTestFile(t, dir, "mods/旧版本.jar", "old")
	check := v2Check(map[string]string{"mods/新版本.jar": "new"}, "")
	p := v2Prepare(t, dir, check)
	path, err := windows.UTF16PtrFromString(old)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	stats, applyErr := ApplyPreparedModPatch(t.Context(), p, p.RemovalPaths, nil, nil)
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	if applyErr == nil || stats.Removed != 0 || stats.BackupPath == "" {
		t.Fatalf("未保留被占用的 Mod 及备份: %+v %v", stats, applyErr)
	}
	assertBody(t, dir, "mods/旧版本.jar", "old")
	assertBody(t, stats.BackupPath, "files/mods/旧版本.jar", "old")
	if _, err := os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("占用失败时不应保存状态: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	retry := v2Prepare(t, dir, check)
	stats, err = ApplyPreparedModPatch(t.Context(), retry, retry.RemovalPaths, nil, nil)
	if err != nil || stats.Removed != 1 {
		t.Fatalf("释放句柄后无法恢复: %+v %v", stats, err)
	}
}

func TestWindowsSharedJunctionProtectsResourcePack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 实例")
	writePatchTestFile(t, dir, "mods/Keep.jar", "keep")
	writePatchTestFile(t, dir, "共享/自定义.zip", "user")
	for _, rel := range []string{"resourcepacks", "mods/别名"} {
		link := filepath.Join(dir, filepath.FromSlash(rel))
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Join(dir, "共享")).CombinedOutput(); err != nil {
			t.Fatalf("创建目录联接: %v %s", err, out)
		}
	}
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	if len(p.RemovalPaths) != 1 || p.RemovalPaths[0] != "别名/自定义.zip" {
		t.Fatalf("候选列表 %q", p.RemovalPaths)
	}
	stats, err := ApplyPreparedModPatch(t.Context(), p, p.RemovalPaths, nil, nil)
	if err == nil || stats.BackupPath != "" || stats.Removed != 0 {
		t.Fatalf("误清理共享资源包: %+v %v", stats, err)
	}
	assertBody(t, dir, "resourcepacks/自定义.zip", "user")
}
