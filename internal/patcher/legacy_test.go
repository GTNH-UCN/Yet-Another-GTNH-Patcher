package patcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestDetectLegacyModsExactNames(t *testing.T) {
	gameDir := t.TempDir()
	mods := filepath.Join(gameDir, "mods")
	if err := os.Mkdir(mods, 0o755); err != nil {
		t.Fatal(err)
	}
	// 独立列出需求清单，避免实现误删或遗漏文件名时测试仍然通过。
	want := []string{
		"TwistSpaceTechnology-0.8.5.jar", "ysmu-3.1.jar", "pico8-0.4.1.jar",
		"gtnhplanner-0.2.0-beta.3.jar", "flamechunk-1.0.1.jar", "neb-1.0.4-1.7.10.jar",
		"ae2thing-1.4.3.jar", "programmablehatches-0.2.1p11.jar", "spark-1.10.19-forge1710.jar",
		"minopp-1.2.3.jar", "functionalstorage-1.2.5.jar", "worldedit-1.0.2.jar",
		"neiguess-1.2.2.jar", "EZMiner-6.6.jar", "ae2_auto_pattern_upload-1.1.3-gtnh2.9.0.jar",
		"appliedcooking-1.9-gtnh.jar", "OmniOcularUnofficial-v1.7.2.jar", "bqext-0.2.5.jar",
		"G-Ray-0.1.0.jar", "World-Tooltips-1.7.10-1.2.3-79.jar", "trashslot-mc1.7.10-1.0.31.jar",
		"vmtweak-v0.0.5-GTNH290-rc2.jar", "msbf-v1.0.jar", "jmsync-build-5-main.1+32e22c89d4.jar",
	}
	for _, name := range append(append([]string{}, want...), "ysmu-3.2.jar", "Custom.jar", "ysmu-3.1__yagp__.jar", "__yagp__ysmu-3.1.jar", "jmsync-build-6-main.1+32e22c89d4.jar") {
		writeLegacyTestFile(t, mods, name)
	}
	if err := os.Mkdir(filepath.Join(mods, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeLegacyTestFile(t, filepath.Join(mods, "nested"), "ysmu-3.1.jar")
	sort.Strings(want)
	got, err := DetectLegacyMods(gameDir)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("DetectLegacyMods() = %v, %v; want %v", got, err, want)
	}
}

func TestDetectLegacyModsMissingAndNonRegular(t *testing.T) {
	gameDir := t.TempDir()
	if got, err := DetectLegacyMods(gameDir); err != nil || len(got) != 0 {
		t.Fatalf("missing mods = %v, %v", got, err)
	}
	mods := filepath.Join(gameDir, "mods")
	if err := os.MkdirAll(filepath.Join(mods, "ysmu-3.1.jar"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "external.jar")
	if err := os.WriteFile(outside, []byte("external"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(mods, "pico8-0.4.1.jar")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got, err := DetectLegacyMods(gameDir); err != nil || len(got) != 0 {
		t.Fatalf("non-regular mods = %v, %v", got, err)
	}
	linkedGame := t.TempDir()
	if err := os.Symlink(mods, filepath.Join(linkedGame, "mods")); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectLegacyMods(linkedGame); err == nil {
		t.Fatal("symlink mods directory must be rejected")
	}
}

func TestRemoveLegacyModsOnlyConfirmedAndIdempotent(t *testing.T) {
	gameDir := t.TempDir()
	mods := filepath.Join(gameDir, "mods")
	if err := os.Mkdir(mods, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ysmu-3.1.jar", "pico8-0.4.1.jar", "Custom.jar", "ysmu-3.2.jar", "ysmu-3.1__yagp__.jar"} {
		writeLegacyTestFile(t, mods, name)
	}
	removed, err := RemoveLegacyMods(context.Background(), gameDir, []string{"ysmu-3.1.jar", "ysmu-3.1.jar"}, []string{"ysmu-3.1__yagp__.jar"})
	if err != nil || !reflect.DeepEqual(removed, []string{"ysmu-3.1.jar"}) {
		t.Fatalf("removal = %v, %v", removed, err)
	}
	for _, name := range []string{"pico8-0.4.1.jar", "Custom.jar", "ysmu-3.2.jar", "ysmu-3.1__yagp__.jar"} {
		if _, err := os.Stat(filepath.Join(mods, name)); err != nil {
			t.Fatalf("unconfirmed file %s changed: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(mods, "ysmu-3.1.jar")); !os.IsNotExist(err) {
		t.Fatalf("confirmed old file remains: %v", err)
	}
	if again, err := RemoveLegacyMods(context.Background(), gameDir, []string{"ysmu-3.1.jar"}, []string{"ysmu-3.1__yagp__.jar"}); err != nil || len(again) != 0 {
		t.Fatalf("idempotent removal = %v, %v", again, err)
	}
}

func TestRemoveLegacyModsPreflightsAllFiles(t *testing.T) {
	for _, tc := range []struct {
		name        string
		confirmed   []string
		remote      []string
		replacement bool
	}{
		{"invalid name", []string{"ysmu-3.1.jar", "../Custom.jar"}, []string{"ysmu-3.1__yagp__.jar"}, true},
		{"not remote", []string{"ysmu-3.1.jar", "pico8-0.4.1.jar"}, []string{"ysmu-3.1__yagp__.jar"}, true},
		{"missing replacement", []string{"ysmu-3.1.jar", "pico8-0.4.1.jar"}, []string{"ysmu-3.1__yagp__.jar", "pico8-0.4.1__yagp__.jar"}, true},
		{"no local replacement", []string{"ysmu-3.1.jar"}, []string{"ysmu-3.1__yagp__.jar"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gameDir := t.TempDir()
			mods := filepath.Join(gameDir, "mods")
			if err := os.Mkdir(mods, 0o755); err != nil {
				t.Fatal(err)
			}
			writeLegacyTestFile(t, mods, "ysmu-3.1.jar")
			writeLegacyTestFile(t, mods, "pico8-0.4.1.jar")
			if tc.replacement {
				writeLegacyTestFile(t, mods, "ysmu-3.1__yagp__.jar")
			}
			removed, err := RemoveLegacyMods(context.Background(), gameDir, tc.confirmed, tc.remote)
			if err == nil || len(removed) != 0 {
				t.Fatalf("unsafe plan accepted or partly deleted: %v, %v", removed, err)
			}
			for _, name := range []string{"ysmu-3.1.jar", "pico8-0.4.1.jar"} {
				if _, err := os.Stat(filepath.Join(mods, name)); err != nil {
					t.Fatalf("old mod %s changed during preflight: %v", name, err)
				}
			}
		})
	}
}

func TestRemoveLegacyModsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if removed, err := RemoveLegacyMods(ctx, t.TempDir(), []string{"ysmu-3.1.jar"}, []string{"ysmu-3.1__yagp__.jar"}); !errors.Is(err, context.Canceled) || len(removed) != 0 {
		t.Fatalf("canceled removal = %v, %v", removed, err)
	}
}

func TestRemoveLegacyModsRejectsReplacementDependingOnLegacyFile(t *testing.T) {
	gameDir := t.TempDir()
	mods := filepath.Join(gameDir, "mods")
	if err := os.Mkdir(mods, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLegacyTestFile(t, mods, "ysmu-3.1.jar")
	if err := os.Symlink("ysmu-3.1.jar", filepath.Join(mods, "ysmu-3.1__yagp__.jar")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if removed, err := RemoveLegacyMods(context.Background(), gameDir, []string{"ysmu-3.1.jar"}, []string{"ysmu-3.1__yagp__.jar"}); err == nil || len(removed) != 0 {
		t.Fatalf("symlink replacement accepted: %v, %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(mods, "ysmu-3.1.jar")); err != nil {
		t.Fatal("legacy mod must survive rejected replacement")
	}
}

func TestRemoveLegacyModsRejectsNonRegularLegacy(t *testing.T) {
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			gameDir := t.TempDir()
			mods := filepath.Join(gameDir, "mods")
			if err := os.Mkdir(mods, 0o755); err != nil {
				t.Fatal(err)
			}
			writeLegacyTestFile(t, mods, "ysmu-3.1__yagp__.jar")
			legacy := filepath.Join(mods, "ysmu-3.1.jar")
			if kind == "directory" {
				if err := os.Mkdir(legacy, 0o755); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink("ysmu-3.1__yagp__.jar", legacy); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if removed, err := RemoveLegacyMods(context.Background(), gameDir, []string{"ysmu-3.1.jar"}, []string{"ysmu-3.1__yagp__.jar"}); err == nil || len(removed) != 0 {
				t.Fatalf("non-regular legacy accepted: %v, %v", removed, err)
			}
			if _, err := os.Lstat(legacy); err != nil {
				t.Fatalf("non-regular legacy was removed: %v", err)
			}
		})
	}
}

func TestLegacyReplacementsAcceptsPublishedAndNewerVersions(t *testing.T) {
	var confirmed, remote []string
	for name := range legacyModNames {
		confirmed = append(confirmed, name)
		remote = append(remote, strings.TrimSuffix(name, ".jar")+ManagedSuffix)
	}
	got, err := legacyReplacements(confirmed, remote)
	if err != nil || len(got) != 24 {
		t.Fatalf("current published replacements = %v, %v", got, err)
	}
	for _, name := range confirmed {
		if got[name] != strings.TrimSuffix(name, ".jar")+ManagedSuffix {
			t.Fatalf("wrong current replacement for %s: %s", name, got[name])
		}
	}

	got, err = legacyReplacements(
		[]string{"ysmu-3.1.jar", "OmniOcularUnofficial-v1.7.2.jar", "World-Tooltips-1.7.10-1.2.3-79.jar", "trashslot-mc1.7.10-1.0.31.jar", "jmsync-build-5-main.1+32e22c89d4.jar"},
		[]string{"ysmu-4.0__yagp__.jar", "OmniOcularUnofficial-v2.0__yagp__.jar", "World-Tooltips-1.7.10-2.0__yagp__.jar", "trashslot-mc1.7.10-1.0.32__yagp__.jar", "jmsync-build-6-main.2+abcdef__yagp__.jar"},
	)
	if err != nil || got["ysmu-3.1.jar"] != "ysmu-4.0__yagp__.jar" || got["OmniOcularUnofficial-v1.7.2.jar"] != "OmniOcularUnofficial-v2.0__yagp__.jar" || got["jmsync-build-5-main.1+32e22c89d4.jar"] != "jmsync-build-6-main.2+abcdef__yagp__.jar" || len(got) != 5 {
		t.Fatalf("newer replacements = %v, %v", got, err)
	}
}

func TestLegacyReplacementsRejectsLookalikesAndAmbiguity(t *testing.T) {
	for _, remote := range [][]string{
		{"__yagp__ysmu-3.1.jar"},
		{"ysmu-3.1.jar__yagp__"},
		{"ysmu-3.1__yagp__.jar.disabled"},
		{"ysmu-helper-4__yagp__.jar"},
		{"ysmu-__yagp__.jar"},
		{"ysmu-v__yagp__.jar"},
		{"ysmu-vv4__yagp__.jar"},
		{"ysmu-4__yagp__.zip"},
		{"YSMU-4__yagp__.jar"},
		{"ysmu-4/other__yagp__.jar"},
		{`ysmu-4\other__yagp__.jar`},
		{"ysmu-3.1__yagp__.jar", "ysmu-4.0__yagp__.jar"},
	} {
		if got, err := legacyReplacements([]string{"ysmu-3.1.jar"}, remote); err == nil {
			t.Errorf("unsafe remote candidates %v accepted: %v", remote, got)
		}
	}
	got, err := legacyReplacements([]string{"ysmu-3.1.jar", "ysmu-3.1.jar"}, []string{"ysmu-4.0__yagp__.jar", "ysmu-4.0__yagp__.jar"})
	if err != nil || len(got) != 1 || got["ysmu-3.1.jar"] != "ysmu-4.0__yagp__.jar" {
		t.Fatalf("duplicate identical candidates must not be ambiguous: %v, %v", got, err)
	}
	if _, err := legacyReplacements([]string{"ysmu-4.0.jar"}, []string{"ysmu-4.0__yagp__.jar"}); err == nil {
		t.Fatal("newer manual filename must remain outside exact legacy allowlist")
	}
}

func TestRemoveLegacyModsAcceptsNewerManagedVersion(t *testing.T) {
	gameDir := t.TempDir()
	mods := filepath.Join(gameDir, "mods")
	if err := os.Mkdir(mods, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ysmu-3.1.jar", "ysmu-3.2.jar", "ysmu-4.0__yagp__.jar"} {
		writeLegacyTestFile(t, mods, name)
	}
	removed, err := RemoveLegacyMods(context.Background(), gameDir, []string{"ysmu-3.1.jar"}, []string{"ysmu-4.0__yagp__.jar"})
	if err != nil || !reflect.DeepEqual(removed, []string{"ysmu-3.1.jar"}) {
		t.Fatalf("newer managed version removal = %v, %v", removed, err)
	}
	for _, name := range []string{"ysmu-3.2.jar", "ysmu-4.0__yagp__.jar"} {
		if _, err := os.Stat(filepath.Join(mods, name)); err != nil {
			t.Fatalf("replacement or unlisted file %s must remain: %v", name, err)
		}
	}
}

func writeLegacyTestFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
}
