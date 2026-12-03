package patcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestAbsoluteDirectoryLinksAndJunctions(t *testing.T) {
	kinds := []string{"mods", "nested", "config"}
	if runtime.GOOS == "windows" {
		kinds = append(kinds, "junction")
	}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "shared/value.jar", "keep")
			rel, link := "mods/value.jar", "mods"
			files := map[string]string{rel: "keep"}
			if kind == "nested" {
				rel, link = "mods/nested/value.jar", "mods/nested"
				files = map[string]string{rel: "keep"}
			} else if kind == "config" {
				writePatchTestFile(t, dir, "mods/keep.jar", "keep")
				rel, link = "config/value.jar", "config"
				files = map[string]string{"mods/keep.jar": "keep", rel: "keep"}
			}
			target := filepath.Join(dir, "shared")
			if kind == "junction" {
				if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dir, link), target).CombinedOutput(); err != nil {
					t.Fatalf("创建 Junction: %v: %s", err, out)
				}
			} else {
				createInstanceLink(t, dir, link, target)
			}
			p := v2Prepare(t, dir, v2Check(files, ""))
			if _, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			assertBody(t, dir, rel, "keep")
		})
	}
}

func TestLinkParentDotDotCannotBreakRetainedFile(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/sub/old.jar", "old")
	if err := os.MkdirAll(filepath.Join(dir, "mods/sub/nested"), 0755); err != nil {
		t.Fatal(err)
	}
	createInstanceLink(t, dir, "hop", "mods/sub/nested")
	createInstanceLink(t, dir, "mods/keep.jar", "../hop/../old.jar")
	if runtime.GOOS == "windows" {
		// Win32 不按 POSIX 顺序解析这个链接，实际打开时是断链，应在准备阶段拒绝。
		p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, v2Check(map[string]string{"mods/keep.jar": "old"}, ""), dir)
		if p != nil {
			defer p.Close()
		}
		if err == nil {
			t.Fatal("Windows 断链未在预检阶段拒绝")
		}
		assertBody(t, dir, "mods/sub/old.jar", "old")
		return
	}
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "old"}, ""))
	stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
	if err == nil || stats.Removed != 0 || stats.BackupPath != "" {
		t.Fatalf("依赖必须在任何应用写入前拒绝: %+v %v", stats, err)
	}
	assertBody(t, dir, "mods/keep.jar", "old")
	assertBody(t, dir, "mods/sub/old.jar", "old")
}

func TestDeletionOrderingPreservesPhysicalParentSemantics(t *testing.T) {
	kinds := []string{"outside-alias"}
	if runtime.GOOS != "windows" {
		kinds = append(kinds, "dotdot") // Windows 对该路径的断链拒绝由上一个用例验证。
	}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			writePatchTestFile(t, dir, "mods/sub/A.jar", "old")
			if err := os.MkdirAll(filepath.Join(dir, "mods/sub/nested"), 0755); err != nil {
				t.Fatal(err)
			}
			if kind == "dotdot" {
				createInstanceLink(t, dir, "hop", "mods/sub/nested")
				createInstanceLink(t, dir, "mods/Z.jar", "../hop/../A.jar")
			} else {
				aliasDir := t.TempDir()
				createInstanceLink(t, aliasDir, "instance", dir)
				createInstanceLink(t, dir, "mods/Z.jar", filepath.Join(aliasDir, "instance/mods/sub/A.jar"))
			}
			p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
			ordered, err := p.orderDeletions(p.RemovalPaths)
			if err != nil || !slices.Equal(ordered, []string{"Z.jar", "sub/A.jar"}) {
				t.Fatalf("删除顺序 %v: %v", ordered, err)
			}
			stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
			if err != nil || stats.Removed != 2 {
				t.Fatalf("删除 %+v: %v", stats, err)
			}
			assertBody(t, stats.BackupPath, "files/mods/sub/A.jar", "old")
		})
	}
}

func TestInverseInstalledAliasUpdatesWithoutFalseTamper(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "new") }))
	defer server.Close()
	for _, target := range []string{"mods/link.jar", "config/link.cfg"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/real.jar", "old")
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			writePatchTestFile(t, dir, IgnorePath, "real.jar\n")
			createInstanceLink(t, dir, target, "../mods/real.jar")
			files := map[string]string{"mods/keep.jar": "keep", target: "new"}
			p := v2Prepare(t, dir, v2Check(files, server.URL))
			stats, err := ApplyPreparedModPatch(context.Background(), p, nil, nil, nil)
			if err != nil || stats.Updated != 1 {
				t.Fatalf("受控别名更新 %+v: %v", stats, err)
			}
			assertBody(t, dir, "mods/real.jar", "new")
			assertBody(t, stats.BackupPath, "files/"+target, "old")
			info, err := os.Lstat(filepath.Join(dir, target))
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("链接被替换: %v", err)
			}
		})
	}
}

func TestDirectoryAliasCannotCleanOtherPayloadRoots(t *testing.T) {
	for _, top := range []string{"config", "scripts", "resources", "resourcepacks", "shaderpacks"} {
		t.Run(top, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			writePatchTestFile(t, dir, top+"/user.cfg", "user")
			createInstanceLink(t, dir, "mods/alias", "../"+top)
			p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
			stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
			if err == nil || stats.Removed != 0 || stats.BackupPath != "" {
				t.Fatalf("越界清理未在写入前拒绝: %+v %v", stats, err)
			}
			assertBody(t, dir, top+"/user.cfg", "user")
		})
	}
}

func TestRemoveFileLinkKeepsReadonlyConfigTarget(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	target := writePatchTestFile(t, dir, "config/user.cfg", "user")
	if err := os.Chmod(target, 0444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(target, 0644) })
	createInstanceLink(t, dir, "mods/alias.jar", "../config/user.cfg")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	stats, err := ApplyPreparedModPatch(context.Background(), p, p.RemovalPaths, nil, nil)
	if err != nil || stats.Removed != 1 {
		t.Fatalf("仅删链接 %+v: %v", stats, err)
	}
	assertBody(t, dir, "config/user.cfg", "user")
	assertBody(t, stats.BackupPath, "files/mods/alias.jar", "user")
}

func TestManagementIgnoreSpellingNeverSilentlyDisablesRules(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, "mods/user.jar", "user")
	writePatchTestFile(t, dir, "mods/.YAGCIGNORE", "user.jar\n")
	_, canonicalErr := os.Stat(filepath.Join(dir, IgnorePath))
	p, err := PrepareModPatch(context.Background(), migrationDirectProxy(), 1, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""), dir)
	if p != nil {
		defer p.Close()
	}
	if errors.Is(canonicalErr, os.ErrNotExist) {
		if err == nil || !strings.Contains(err.Error(), "大小写") {
			t.Fatalf("大小写规则被静默忽略: %v", err)
		}
	} else if canonicalErr != nil || err != nil || len(p.RemovalPaths) != 0 {
		t.Fatalf("同一目录项的规则未生效: %v %v", canonicalErr, err)
	}
}

func TestCaseDistinctHardlinksRemainSeparateEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("该用例验证大小写敏感目录中的两个真实条目")
	}
	dir := t.TempDir()
	lower := writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	if err := os.Link(lower, filepath.Join(dir, "mods/Keep.jar")); err != nil {
		t.Fatal(err)
	}
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	stats, err := ApplyPreparedModPatch(context.Background(), p, []string{"Keep.jar"}, nil, nil)
	if err != nil || stats.Removed != 1 {
		t.Fatalf("独立硬链接被混为大小写别名: %+v %v", stats, err)
	}
	assertBody(t, dir, "mods/keep.jar", "keep")
}

func TestManifestAndArchiveRejectParentCaseConflicts(t *testing.T) {
	for _, dirs := range [][]string{nil, {"mods/sub"}} {
		files := map[string]string{"mods/Sub/a.jar": "a"}
		if dirs == nil {
			files["mods/sub/b.jar"] = "b"
		}
		m := v2Check(files, "").manifest
		m.Directories = dirs
		if err := validateManifest(m); err == nil {
			t.Fatal("清单接受父目录大小写冲突")
		}
		entries := []archiveEntry{}
		for name := range files {
			entries = append(entries, archiveEntry{relPath: name})
		}
		for _, dir := range dirs {
			entries = append(entries, archiveEntry{relPath: dir, isDir: true})
		}
		for range 2 {
			if _, err := prepareArchiveEntries(entries, ExtractOptions{}); err == nil {
				t.Fatal("汉化接受父目录大小写冲突")
			}
			slices.Reverse(entries)
		}
	}
	valid := []archiveEntry{{relPath: "mods/Sub/a.jar"}, {relPath: "mods/Sub", isDir: true}, {relPath: "mods/Sub/b.jar"}}
	for range 2 {
		if err := validateArchivePaths(valid); err != nil {
			t.Fatal(err)
		}
		slices.Reverse(valid)
	}
}

func TestTranslationCannotOverwriteManagementData(t *testing.T) {
	for _, rel := range []string{StateFileName, IgnorePath, ".yagp-backups/previous/data.cfg"} {
		for _, alias := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/alias=%v", rel, alias), func(t *testing.T) {
				dir := t.TempDir()
				writePatchTestFile(t, dir, rel, "original")
				path := rel
				if alias {
					path = "config/alias.cfg"
					createInstanceLink(t, dir, path, "../"+rel)
				}
				archive := filepath.Join(t.TempDir(), "translation.zip")
				createZip(t, archive, map[string]string{path: "bad", "config/new.cfg": "new"})
				stats, err := ExtractArchive(context.Background(), archive, dir, ExtractOptions{})
				if err == nil || stats.Added+stats.Updated != 0 {
					t.Fatalf("管理文件保护必须在写入前失败: %+v %v", stats, err)
				}
				assertBody(t, dir, rel, "original")
				if _, err := os.Stat(filepath.Join(dir, "config/new.cfg")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("预检失败后安装了其他文件")
				}
			})
		}
	}
}

func TestTranslationReadonlyStateFailsBeforeDownload(t *testing.T) {
	dir := t.TempDir()
	state := writePatchTestFile(t, dir, StateFileName, "{}")
	if err := os.Chmod(state, 0444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(state, 0644) })
	_, err := InstallTranslation(context.Background(), migrationDirectProxy(), 1, TranslationCheck{}, dir, false, nil)
	if err == nil || !strings.Contains(err.Error(), "状态不可写") {
		t.Fatalf("只读状态未提前拒绝: %v", err)
	}
	assertBody(t, dir, StateFileName, "{}")
}

func TestIgnoredCaseVariantStillDetectsChanges(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("忽略列表大小写匹配沿用 Windows 路径规则")
	}
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, "mods/MyHud.jar", "original")
	writePatchTestFile(t, dir, IgnorePath, "myhud.jar\n")
	p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
	if len(p.RemovalPaths) != 0 {
		t.Fatalf("忽略未匹配实际文件: %v", p.RemovalPaths)
	}
	writePatchTestFile(t, dir, "mods/MyHud.jar", "changed")
	if err := p.recheck(context.Background(), false); err == nil || !strings.Contains(err.Error(), "忽略文件") {
		t.Fatalf("不同大小写的忽略项绕过身份校验: %v", err)
	}
}

func TestCaseAliasDependencyUsesActualDirectoryEntry(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/Foo.jar", "keep")
	if _, err := os.Stat(filepath.Join(dir, "mods/foo.jar")); errors.Is(err, os.ErrNotExist) {
		t.Skip("需要大小写不敏感文件系统；不能用交叉构建代替此运行证据")
	} else if err != nil {
		t.Fatal(err)
	}
	root, err := openInstanceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.root.Close()
	same, err := root.sameDirectoryEntry("mods/Foo.jar", "mods/foo.jar")
	if err != nil || !same {
		t.Fatalf("未识别同一目录项: %v %v", same, err)
	}
	// 直接检查两种路径拼写，覆盖 Linux 不敏感卷上的候选/目标冲突。
	removals, err := root.removalEntries([]string{"Foo.jar"})
	if err != nil {
		t.Fatal(err)
	}
	if err := root.checkRemovalDependency("mods/foo.jar", removals); err == nil {
		t.Fatal("清理允许删除保留目标的大小写别名")
	}
	assertBody(t, dir, "mods/Foo.jar", "keep")
}

func TestStaleIgnoreDoesNotBlockConfirmedRemoval(t *testing.T) {
	for _, extra := range []string{"optional", "extra.jar"} {
		t.Run(extra, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			writePatchTestFile(t, dir, "mods/"+extra, "extra")
			writePatchTestFile(t, dir, IgnorePath, "optional/old.jar\n")
			p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "keep"}, ""))
			stats, err := ApplyPreparedModPatch(context.Background(), p, []string{extra}, nil, nil)
			if err != nil || stats.Removed != 1 {
				t.Fatalf("过时忽略项阻止已确认清理: %+v %v", stats, err)
			}
			assertBody(t, dir, "mods/keep.jar", "keep")
			assertBody(t, stats.BackupPath, "files/mods/"+extra, "extra")
			assertBody(t, dir, IgnorePath, "optional/old.jar\n")
		})
	}
}

func TestCancellationStopsRemainingEmptyDirectories(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	check := v2Check(map[string]string{"mods/keep.jar": "keep"}, "")
	check.manifest.Directories = []string{"mods/first", "mods/second"}
	p := v2Prepare(t, dir, check)
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := cancelAfterDirectoryContext{Context: base, path: filepath.Join(dir, "mods/first"), cancel: cancel}
	_, err := ApplyPreparedModPatch(ctx, p, nil, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("未传播目录创建期间的取消: %v", err)
	}
	if _, err := os.Stat(ctx.path); err != nil {
		t.Fatalf("测试未到达目录创建阶段: %v", err)
	}
	for _, rel := range []string{"mods/second", StateFileName} {
		if _, err := os.Stat(filepath.Join(dir, rel)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("取消后仍创建 %s: %v", rel, err)
		}
	}
}

// 在首个目录建立后触发取消，避免回归测试依赖 goroutine 的调度时机。
type cancelAfterDirectoryContext struct {
	context.Context
	path   string
	cancel context.CancelFunc
}

func (c cancelAfterDirectoryContext) Err() error {
	if _, err := os.Stat(c.path); err == nil {
		c.cancel()
	}
	return c.Context.Err()
}
