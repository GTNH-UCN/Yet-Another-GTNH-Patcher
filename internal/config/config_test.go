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
	gameRoot := t.TempDir()
	gameA := filepath.Join(gameRoot, "gtnh-a", ".minecraft")
	gameB := filepath.Join(gameRoot, "gtnh-b", ".minecraft")
	cfg.SetGameDir(gameA)
	cfg.SetGameDir(gameB)
	cfg.SetGameDir(gameA)

	if len(cfg.RecentGameDirs) != 2 || cfg.RecentGameDirs[0] != gameA {
		t.Fatalf("unexpected recent dirs order/dedup: %+v", cfg.RecentGameDirs)
	}

	if err := cfg.Save(cfgPath); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.DownloadThreads != 16 || loaded.ProxyMode != ProxyModeCustom || loaded.GameDir != gameA {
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

func TestInvalidConfigIsNotReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, contents := range []string{`{"game_dir":"D:\Games"}`, `{"mod_patch_repo":"https://github.com/owner/repo"}`} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatal("invalid configuration accepted")
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != contents {
			t.Fatalf("configuration was changed after failed load: %q, %v", got, err)
		}
	}
	cfg := Default()
	cfg.ModPatchRepo = "owner/repo?token=private"
	if err := cfg.Save(path); err == nil {
		t.Fatal("invalid repository saved")
	}
}

func TestRepositoryInput(t *testing.T) {
	for _, input := range []string{"owner/repo", " GTNH-UCN/GTNH2026-Patch/ ", "owner/repo_name.v2"} {
		if _, err := NormalizeRepository(input, false); err != nil {
			t.Fatalf("valid repository %q rejected: %v", input, err)
		}
	}
	for _, input := range []string{"", "owner", "owner/repo/branch", "https://github.com/owner/repo", "owner/..", "owner/repo#main", "owner/re po"} {
		if _, err := NormalizeRepository(input, false); err == nil {
			t.Fatalf("invalid repository %q accepted", input)
		}
	}
	if got, err := NormalizeRepository(" ", true); err != nil || got != "" {
		t.Fatalf("disabled source rejected: %q %v", got, err)
	}
}
