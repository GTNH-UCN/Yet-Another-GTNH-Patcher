package patcher

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

func TestExtractArchiveFiltersDocsAndBlocksZipSlip(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "trans.zip")
	createZip(t, zipPath, map[string]string{
		"看我.md":                  "readme doc",
		"GTNH介绍.txt":             "intro doc",
		"GregTech_zh_CN.lang":    "lang=zh_CN",
		"config/txloader/a.lang": "hello=世界",
	})

	gameDir := filepath.Join(tmp, ".minecraft")
	stats, err := ExtractArchive(context.Background(), zipPath, gameDir, ExtractOptions{
		ExcludeRootDocs: true,
		IncrementalHash: true,
	})
	if err != nil {
		t.Fatalf("ExtractArchive failed: %v", err)
	}
	if stats.Added != 2 || stats.Skipped != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if _, err := os.Stat(filepath.Join(gameDir, "看我.md")); !os.IsNotExist(err) {
		t.Fatal("expected 看我.md to be excluded")
	}
	if _, err := os.Stat(filepath.Join(gameDir, "GregTech_zh_CN.lang")); err != nil {
		t.Fatal("expected GregTech_zh_CN.lang to be extracted")
	}

	// 验证恶意越界路径拦截
	evilZip := filepath.Join(tmp, "evil.zip")
	createZip(t, evilZip, map[string]string{
		"../../escape.txt": "pwn",
	})
	if _, err := ExtractArchive(context.Background(), evilZip, gameDir, ExtractOptions{}); err == nil {
		t.Fatal("expected ZipSlip traversal path to be rejected")
	}
}

func TestYAGPManagedModsIncrementalSync(t *testing.T) {
	gameDir := filepath.Join(t.TempDir(), ".minecraft")
	modsDir := filepath.Join(gameDir, "mods")
	cfgDir := filepath.Join(gameDir, "config")
	if err := os.MkdirAll(modsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 准备本地初始文件：
	// 1. 原包模组与玩家自加模组（绝不能被删除）
	_ = os.WriteFile(filepath.Join(modsDir, "gregtech-5.09.jar"), []byte("base-gt"), 0o644)
	_ = os.WriteFile(filepath.Join(modsDir, "CustomPlayerMod.jar"), []byte("player-mod"), 0o644)
	// 2. 本地过期的 __yagp__ 模组（远端已移除，应被自动清理）
	_ = os.WriteFile(filepath.Join(modsDir, "old-1.0__yagp__.jar"), []byte("obsolete"), 0o644)
	// 3. 本地哈希一致的 __yagp__ 模组（应跳过重复下载）
	keepBytes := []byte("unchanged-mod-binary")
	_ = os.WriteFile(filepath.Join(modsDir, "keep-2.0__yagp__.jar"), keepBytes, 0o644)
	// 4. 本地同名但内容陈旧的 __yagp__ 模组（应优先采用远端覆盖）
	_ = os.WriteFile(filepath.Join(modsDir, "hotfix__yagp__.jar"), []byte("local-stale-v1"), 0o644)

	remoteFiles := map[string][]byte{
		"/files/keep-2.0__yagp__.jar":  keepBytes,
		"/files/hotfix__yagp__.jar":    []byte("remote-fresh-v2"),
		"/files/added-1.0__yagp__.jar": []byte("brand-new-mod"),
		"/files/gtnh.cfg":              []byte("B:enableOptimization=true\n"),
	}

	var keepHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files/keep-2.0__yagp__.jar" {
			keepHits++
		}
		data, ok := remoteFiles[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	manifest := &PatchManifest{
		Version: "2026.12.01",
		Files: []PatchManifestFile{
			{
				Path:   "mods/keep-2.0__yagp__.jar",
				SHA256: shaHex(keepBytes),
				Size:   int64(len(keepBytes)),
				URL:    srv.URL + "/files/keep-2.0__yagp__.jar",
			},
			{
				Path:   "mods/hotfix__yagp__.jar",
				SHA256: shaHex(remoteFiles["/files/hotfix__yagp__.jar"]),
				Size:   int64(len(remoteFiles["/files/hotfix__yagp__.jar"])),
				URL:    srv.URL + "/files/hotfix__yagp__.jar",
			},
			{
				Path:   "mods/added-1.0__yagp__.jar",
				SHA256: shaHex(remoteFiles["/files/added-1.0__yagp__.jar"]),
				Size:   int64(len(remoteFiles["/files/added-1.0__yagp__.jar"])),
				URL:    srv.URL + "/files/added-1.0__yagp__.jar",
			},
			{
				Path:   "config/gtnh.cfg",
				SHA256: shaHex(remoteFiles["/files/gtnh.cfg"]),
				Size:   int64(len(remoteFiles["/files/gtnh.cfg"])),
				URL:    srv.URL + "/files/gtnh.cfg",
			},
		},
	}

	chk := ModPatchCheck{
		Mode:          ModPatchManifest,
		Repo:          "GTNH-UCN/ModPatch",
		RemoteVersion: manifest.Version,
		Ready:         true,
		manifest:      manifest,
	}

	stats, err := runModPatchTest(context.Background(), proxy.State{Mode: config.ProxyModeDirect}, 4, chk, gameDir, true, nil, nil)
	if err != nil {
		t.Fatalf("patch sync failed: %v", err)
	}

	if keepHits != 0 {
		t.Fatalf("expected unchanged keep-2.0__yagp__.jar not to be downloaded, got %d hits", keepHits)
	}
	if stats.Added != 2 || stats.Updated != 1 || stats.Unchanged != 1 || stats.Removed != 1 {
		t.Fatalf("unexpected incremental sync stats: %+v", stats)
	}

	// 验证原包模组与玩家模组完好无损
	if _, err := os.Stat(filepath.Join(modsDir, "gregtech-5.09.jar")); err != nil {
		t.Fatal("base mod gregtech-5.09.jar must not be removed")
	}
	if _, err := os.Stat(filepath.Join(modsDir, "CustomPlayerMod.jar")); err != nil {
		t.Fatal("player mod CustomPlayerMod.jar must not be removed")
	}
	// 验证旧 old-1.0__yagp__.jar 已清理
	if _, err := os.Stat(filepath.Join(modsDir, "old-1.0__yagp__.jar")); !os.IsNotExist(err) {
		t.Fatal("obsolete old-1.0__yagp__.jar should have been removed")
	}
	// 验证冲突模组已被远端内容覆盖
	gotHotfix, _ := os.ReadFile(filepath.Join(modsDir, "hotfix__yagp__.jar"))
	if string(gotHotfix) != "remote-fresh-v2" {
		t.Fatalf("expected remote content to win, got %q", string(gotHotfix))
	}
}

func TestArchiveTracksSuffixManagedMods(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "patch.zip")
	createZip(t, archive, map[string]string{
		"patch/mods/ysmu-3.1__yagp__.jar": "managed mod",
		"patch/config/gtnh.cfg":           "configuration",
	})
	gameDir := filepath.Join(dir, ".minecraft")
	stats, err := ExtractArchive(context.Background(), archive, gameDir, ExtractOptions{IncrementalHash: true})
	if err != nil || len(stats.ModFiles) != 1 || stats.ModFiles[0] != "ysmu-3.1__yagp__.jar" {
		t.Fatalf("archive suffix tracking = %+v, %v", stats, err)
	}
	got, err := os.ReadFile(filepath.Join(gameDir, "mods", "ysmu-3.1__yagp__.jar"))
	if err != nil || string(got) != "managed mod" {
		t.Fatalf("archive changed suffix filename: %q, %v", got, err)
	}
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func createZip(t *testing.T, dest string, files map[string]string) {
	t.Helper()
	f, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}
