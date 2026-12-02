package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigSaveLoadAndRecentDeduplication(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "yagp", "config.json")
	cfg := Default()
	cfg.ProxyMode = ProxyModeCustom
	cfg.CustomProxyURL = "http://127.0.0.1:7890"
	cfg.DownloadThreads = 16
	cfg.SetGameDir("/games/gtnh-a/.minecraft")
	cfg.SetGameDir("/games/gtnh-b/.minecraft")
	cfg.SetGameDir("/games/gtnh-a/.minecraft")

	if len(cfg.RecentGameDirs) != 2 || cfg.RecentGameDirs[0] != "/games/gtnh-a/.minecraft" {
		t.Fatalf("unexpected recent dirs order/dedup: %+v", cfg.RecentGameDirs)
	}

	if err := cfg.Save(cfgPath); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.DownloadThreads != 16 || loaded.ProxyMode != ProxyModeCustom || loaded.GameDir != "/games/gtnh-a/.minecraft" {
		t.Fatalf("loaded config mismatch: %+v", loaded)
	}
}

func TestDefaultPatchRepoAndExistingPreferences(t *testing.T) {
	if got := Default().ModPatchRepo; got != "GTNH-UCN/GTNH2026-Patch" {
		t.Fatalf("unexpected default repo: %s", got)
	}
	for _, tc := range []struct{ json, want string }{
		{`{"download_threads":4}`, "GTNH-UCN/GTNH2026-Patch"},
		{`{"mod_patch_repo":"Owner/Custom"}`, "Owner/Custom"},
		{`{"mod_patch_repo":""}`, ""},
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(tc.json), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil || cfg.ModPatchRepo != tc.want {
			t.Fatalf("Load(%s) repo=%q, err=%v", tc.json, cfg.ModPatchRepo, err)
		}
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		reloaded, err := Load(path)
		if err != nil || reloaded.ModPatchRepo != tc.want {
			t.Fatalf("round trip changed repo=%q, err=%v", reloaded.ModPatchRepo, err)
		}
	}
}
