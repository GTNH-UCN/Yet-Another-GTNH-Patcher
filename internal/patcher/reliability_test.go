package patcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
)

func TestTranslationProtectsWorldsBeforeAnyWrite(t *testing.T) {
	for _, name := range []string{"saves", "JourneyMap", "schematics", "wrapped", "link", "shared"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "模组 目录")
			original := name + "/我的世界/level.dat"
			entry, prefix := original, ""
			switch name {
			case "wrapped":
				original, entry, prefix = "saves/level.dat", "saves/level.dat", "汉化包/"
			case "link":
				original, entry = "saves/世界/level.dat", "config/lang.dat"
			case "shared":
				original, entry = "共享/世界/level.dat", "config/世界/level.dat"
			}
			writePatchTestFile(t, dir, original, "玩家存档")
			if name == "link" {
				createInstanceLink(t, dir, entry, "../"+original)
			} else if name == "shared" {
				createInstanceLink(t, dir, "saves", "共享")
				createInstanceLink(t, dir, "config", "共享")
			}
			archive := filepath.Join(t.TempDir(), "汉化.zip")
			createZip(t, archive, map[string]string{prefix + entry: "覆盖", prefix + "GregTech.lang": "其他内容"})
			stats, err := ExtractArchive(t.Context(), archive, dir, ExtractOptions{IncrementalHash: true})
			if err == nil || stats.Added+stats.Updated != 0 {
				t.Errorf("应在预检时停止: %+v %v", stats, err)
			}
			assertBody(t, dir, original, "玩家存档")
		})
	}
}

func TestEmptyTranslationCannotSucceed(t *testing.T) {
	for _, files := range []map[string]string{nil, {"说明/": ""}, {"看我.md": "只有说明"}} {
		archive := filepath.Join(t.TempDir(), "汉化.zip")
		createZip(t, archive, files)
		if _, err := ExtractArchive(t.Context(), archive, t.TempDir(), ExtractOptions{ExcludeRootDocs: true}); err == nil {
			t.Errorf("空汉化包被判定为成功: %v", files)
		}
	}
}

func TestSharedResourceRootCannotBeCleanedThroughMods(t *testing.T) {
	for _, top := range []string{"resourcepacks", "config", "saves"} {
		t.Run(top, func(t *testing.T) {
			dir := t.TempDir()
			writePatchTestFile(t, dir, "mods/keep.jar", "keep")
			writePatchTestFile(t, dir, "共享/子目录/自定义.zip", "user")
			createInstanceLink(t, dir, top, "共享")
			createInstanceLink(t, dir, "mods/alias", "../共享/子目录")
			check := v2Check(map[string]string{"mods/keep.jar": "keep"}, "")
			p, err := PrepareModPatch(t.Context(), migrationDirectProxy(), 1, check, dir)
			if err == nil {
				defer p.Close()
				stats, err := ApplyPreparedModPatch(t.Context(), p, p.RemovalPaths, nil, nil)
				if err == nil || stats.Removed != 0 || stats.BackupPath != "" {
					t.Errorf("清理越过资源目录: %+v %v", stats, err)
				}
			}
			assertBody(t, dir, top+"/子目录/自定义.zip", "user")
		})
	}
}

func TestCleanupRechecksRequiredFilesBeforeDeletingOldMods(t *testing.T) {
	for _, target := range []string{"mods/新.jar", "config/关键.cfg"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"mods/新.jar": "new", "config/关键.cfg": "cfg"}
			for rel, data := range files {
				writePatchTestFile(t, dir, rel, data)
			}
			writePatchTestFile(t, dir, "mods/旧.jar", "old")
			check := v2Check(files, "")
			p := v2Prepare(t, dir, check)
			stats, err := ApplyPreparedModPatch(t.Context(), p, p.RemovalPaths, nil, func(progress StageProgress) {
				if progress.Stage == "cleanup" {
					writePatchTestFile(t, dir, target, "changed")
				}
			})
			if err == nil || stats.Removed != 0 || stats.BackupPath == "" {
				t.Fatalf("目标已损坏，不能清理旧版: %+v %v", stats, err)
			}
			assertBody(t, dir, "mods/旧.jar", "old")
			assertBody(t, stats.BackupPath, "files/mods/旧.jar", "old")
			var journal backupJournal
			body, err := os.ReadFile(filepath.Join(stats.BackupPath, "journal.json"))
			if err != nil || json.Unmarshal(body, &journal) != nil || journal.Status != "failed" || len(journal.Entries) != 1 || journal.Entries[0].Status != "pending" {
				t.Fatalf("失败日志: %s %v", body, err)
			}
			if _, err = os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("错误保存状态: %v", err)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			// 模拟恢复受损文件后重启，复核清理授权并再次同步。
			writePatchTestFile(t, dir, target, files[target])
			for _, removed := range []int{1, 0} {
				retry := v2Prepare(t, dir, check)
				stats, err = ApplyPreparedModPatch(t.Context(), retry, retry.RemovalPaths, nil, nil)
				if err != nil || stats.Removed != removed || stats.Unchanged != 2 {
					t.Fatalf("重新同步: %+v %v", stats, err)
				}
				if err = retry.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestCombinedUpdateRechecksConfirmationBeforeTranslation(t *testing.T) {
	for _, changed := range []string{"mods/我的.jar", "config/lang.cfg", IgnorePath} {
		t.Run(changed, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"mods/keep.jar": "keep", "config/lang.cfg": "lang"}
			for path, data := range files {
				writePatchTestFile(t, dir, path, data)
			}
			writePatchTestFile(t, dir, "mods/我的.jar", "old")
			p := v2Prepare(t, dir, v2Check(files, ""))
			writePatchTestFile(t, dir, changed, "changed")
			// 空附件没有 URL，若误入下载阶段也不会访问网络。
			_, err := p.InstallTranslation(t.Context(), TranslationCheck{}, true, nil)
			if err == nil || !strings.Contains(err.Error(), "实例已变化") {
				t.Fatalf("确认期间的改动未阻止汉化: %v", err)
			}
			assertBody(t, dir, changed, "changed")
			if _, err := os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("不应写入汉化状态: %v", err)
			}
		})
	}
}

func TestReplacedInstanceCannotReceiveAnotherInstancesState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 打开的目录句柄可能阻止移动实例")
	}
	for _, phase := range []string{"prepared", "verify"} {
		t.Run(phase, func(t *testing.T) {
			parent := t.TempDir()
			dir, moved := filepath.Join(parent, "实例"), filepath.Join(parent, "原实例")
			writePatchTestFile(t, dir, "mods/A.jar", "a")
			writePatchTestFile(t, dir, "mods/old.jar", "old")
			p := v2Prepare(t, dir, v2Check(map[string]string{"mods/A.jar": "a"}, ""))
			replace := func() {
				if err := os.Rename(dir, moved); err != nil {
					t.Fatal(err)
				}
				writePatchTestFile(t, dir, "mods/A.jar", "a")
				if err := os.Mkdir(filepath.Join(dir, "mods/1.7.10"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "prepared" {
				replace()
				if _, err := p.InstallTranslation(t.Context(), TranslationCheck{}, true, nil); err == nil || !strings.Contains(err.Error(), "实例目录已被替换") {
					t.Fatalf("汉化未识别实例替换: %v", err)
				}
			}
			stats, err := ApplyPreparedModPatch(t.Context(), p, p.RemovalPaths, nil, func(progress StageProgress) {
				if progress.Stage == phase {
					replace()
				}
			})
			if err == nil || phase == "prepared" && stats.Removed != 0 {
				t.Errorf("未识别实例替换: %+v %v", stats, err)
			}
			if _, err := os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("向其他实例写入状态: %v", err)
			}
		})
	}
}

func TestAmbiguousSnapshotIsNeverReady(t *testing.T) {
	file := fmt.Sprintf(`{"path":"mods/新.jar","size":1,"sha256":%q}`, shaHex([]byte("x")))
	for _, data := range []string{
		`{"schema_version":2,"files":[],"files":[` + file + `]}`,
		`{"schema_version":2,"files":[],"FILES":[` + file + `]}`,
		`{"schema_version":2,"files":[{"path":"mods/旧.jar",` + file[1:] + `]}`,
		`{"schema_version":2,"files":[` + strings.Replace(file, "新", "\xff", 1) + `]}`,
		`{"schema_version":2,"files":[` + strings.Replace(file, "新.jar", "sub/.yagp-backups/a", 1) + `]}`,
	} {
		client := &http.Client{Transport: migrationRoundTripper(func(r *http.Request) (*http.Response, error) {
			body := data
			if strings.HasSuffix(r.URL.Path, "/commits/main") {
				body = `{"sha":"` + strings.Repeat("a", 40) + `"}`
			}
			return patchMetadataResponse(r, 200, body), nil
		})}
		if result, err := CheckModPatch(t.Context(), client, "owner/repo", t.TempDir()); err == nil || result.Ready {
			t.Errorf("不完整或歧义清单已就绪: %q", data)
		}
	}
}

func TestIgnoreRoundTripAndSizeLimit(t *testing.T) {
	t.Run("BOM filename", func(t *testing.T) {
		dir := t.TempDir()
		const name = "\ufeff自定义.jar"
		writePatchTestFile(t, dir, "mods/keep.jar", "ok")
		writePatchTestFile(t, dir, "mods/"+name, "optional")
		check := v2Check(map[string]string{"mods/keep.jar": "ok"}, "")
		p := v2Prepare(t, dir, check)
		if _, err := ApplyPreparedModPatch(t.Context(), p, nil, p.RemovalPaths, nil); err != nil {
			t.Fatal(err)
		}
		retry := v2Prepare(t, dir, check)
		if len(retry.RemovalPaths) != 0 {
			t.Errorf("忽略选择没有保留: %q", retry.RemovalPaths)
		}
		assertBody(t, dir, "mods/"+name, "optional")
	})
	t.Run("size", func(t *testing.T) {
		dir := t.TempDir()
		writePatchTestFile(t, dir, "mods/keep.jar", "ok")
		writePatchTestFile(t, dir, "mods/optional.jar", "optional")
		// 以合法但已过时的短路径构造恰好 1 MiB 的名单，无需创建对应文件。
		var names strings.Builder
		for i := range 4096 {
			fmt.Fprintf(&names, "old/%0251d\n", i)
		}
		body := names.String()
		writePatchTestFile(t, dir, IgnorePath, body)
		p := v2Prepare(t, dir, v2Check(map[string]string{"mods/keep.jar": "ok"}, ""))
		stats, err := ApplyPreparedModPatch(t.Context(), p, nil, p.RemovalPaths, nil)
		if err == nil || !strings.Contains(err.Error(), "1 MiB") || stats.BackupPath != "" {
			t.Errorf("超限名单应在备份前拒绝: %+v", stats)
		}
		got, err := os.ReadFile(filepath.Join(dir, IgnorePath))
		if err != nil || string(got) != body {
			t.Errorf("原名单受损，文件长度 %d: %v", len(got), err)
		}
	})
}

func TestStateRejectsMalformedObject(t *testing.T) {
	dir := t.TempDir()
	for _, data := range []string{"null", `{"translation_tag":"a","translation_tag":"b"}`, "{\"translation_tag\":\"\xff\"}"} {
		writePatchTestFile(t, dir, StateFileName, data)
		if _, err := LoadState(dir); err == nil {
			t.Errorf("错误接受损坏状态: %q", data)
		}
		assertBody(t, dir, StateFileName, data)
	}
}

func TestInterruptedFileWriteKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "config/中文.cfg", "原配置")
	root, err := openInstanceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.root.Close()
	source := io.MultiReader(strings.NewReader("部分数据"), iotest.ErrReader(syscall.ENOSPC))
	if _, err := root.writeStream(t.Context(), "config/中文.cfg", source, false); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	assertBody(t, dir, "config/中文.cfg", "原配置")
	files, err := os.ReadDir(filepath.Join(dir, "config"))
	if err != nil || len(files) != 1 {
		t.Fatalf("临时文件未清理: %v %v", files, err)
	}
}

func TestTranslationRestartAfterInterruptedReinstall(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(t.TempDir(), "汉化.zip")
	files := map[string]string{}
	for i := range 16 {
		files[fmt.Sprintf("config/翻译%d.lang", i)] = "译文"
	}
	createZip(t, archive, files)
	asset := netclient.ReleaseAsset{Name: "汉化.zip", Digest: "sha256:" + shaHex([]byte("same release"))}
	client, _ := releaseTestClient(t, asset)
	original := InstanceState{TranslationTag: "build-3-1", TranslationDigest: asset.Digest, TranslationAsset: asset.Name, ModPatchVersion: "保留 Patch 记录"}
	if err := SaveState(dir, original); err != nil {
		t.Fatal(err)
	}
	check, err := CheckTranslation(t.Context(), client, "owner/repo", dir)
	if err != nil || !check.UpToDate {
		t.Fatalf("初次检查: %+v %v", check, err)
	}
	install := func(ctx context.Context, file string, progress func(StageProgress)) (SyncStats, error) {
		t.Helper()
		root, err := openInstanceRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.root.Close()
		return root.installTranslationArchive(ctx, file, check, true, progress)
	}
	bad := filepath.Join(t.TempDir(), "无效.zip")
	createZip(t, bad, map[string]string{"saves/世界/level.dat": "错"})
	if _, err = install(t.Context(), bad, nil); err == nil {
		t.Fatal("接受了不安全的归档")
	}
	if st, err := LoadState(dir); err != nil || st != original {
		t.Fatalf("预检失败时修改了状态: %+v %v", st, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stats, err := install(ctx, archive, func(p StageProgress) {
		if p.Stage == "extract" && p.Percent > 0 && p.Percent < 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || stats.Added != 15 {
		t.Fatalf("中断: %+v %v", stats, err)
	}
	interrupted, err := CheckTranslation(t.Context(), client, "owner/repo", dir)
	if err != nil || interrupted.UpToDate || !interrupted.Incomplete {
		t.Fatalf("中断后重启: %+v %v", interrupted, err)
	}
	stats, err = install(t.Context(), archive, nil)
	if err != nil || stats.Added != 1 || stats.Unchanged != 15 {
		t.Fatalf("重新安装: %+v %v", stats, err)
	}
	done, err := CheckTranslation(t.Context(), client, "owner/repo", dir)
	if err != nil || !done.UpToDate || done.Incomplete {
		t.Fatalf("成功后重启: %+v %v", done, err)
	}
	if st, err := LoadState(dir); err != nil || st.ModPatchVersion != original.ModPatchVersion {
		t.Fatalf("同时丢失 Patch 状态: %+v %v", st, err)
	}
}

func TestTranslationWithoutDigestChecksAssetName(t *testing.T) {
	dir := t.TempDir()
	if err := SaveState(dir, InstanceState{TranslationTag: "build-3-1", TranslationAsset: "old.zip"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old.zip", "new.zip"} {
		client, _ := releaseTestClient(t, netclient.ReleaseAsset{Name: name})
		check, err := CheckTranslation(t.Context(), client, "owner/repo", dir)
		if err != nil || check.UpToDate != (name == "old.zip") {
			t.Errorf("附件 %s: %+v %v", name, check, err)
		}
	}
}

func TestResolvedParentCollisionStopsBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, "共享/用户.cfg", "保留")
	createInstanceLink(t, dir, "config", "共享")
	createInstanceLink(t, dir, "resourcepacks", "共享")
	files := map[string]string{"config/item": "a", "resourcepacks/item/file.cfg": "b", "mods/keep.jar": "keep"}
	archive := filepath.Join(t.TempDir(), "汉化.zip")
	createZip(t, archive, files)
	stats, err := ExtractArchive(t.Context(), archive, dir, ExtractOptions{})
	if err == nil || stats.Added+stats.Updated != 0 {
		t.Errorf("汉化未提前拒绝冲突: %+v %v", stats, err)
	}
	if p, err := PrepareModPatch(t.Context(), migrationDirectProxy(), 1, v2Check(files, ""), dir); err == nil {
		p.Close()
		t.Fatal("Patch 未提前拒绝冲突")
	}
	assertBody(t, dir, "共享/用户.cfg", "保留")
}

func TestLocalVerificationRejectsAliasesToBackup(t *testing.T) {
	dir := t.TempDir()
	writePatchTestFile(t, dir, "mods/keep.jar", "keep")
	writePatchTestFile(t, dir, ".yagp-backups/old/user.cfg", "user")
	createInstanceLink(t, dir, "config/alias", "../.yagp-backups/old")
	check := v2Check(map[string]string{"mods/keep.jar": "keep", "config/alias/user.cfg": "user"}, "")
	check.manifest.Directories = nil
	if clean, err := isLocalModPatchClean(t.Context(), dir, check.manifest); clean || err == nil {
		t.Errorf("历史备份被判定为可用资源: %t %v", clean, err)
	}
}
