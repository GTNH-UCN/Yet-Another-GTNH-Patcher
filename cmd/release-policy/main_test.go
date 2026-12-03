package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
)

func baselinePolicy() version.RemoteManifest {
	return version.RemoteManifest{LatestVersion: "2.0.0", PromptVersion: "1.5.0", ForceVersion: "1.0.0"}
}

func TestPolicyModesAndVersionOrdering(t *testing.T) {
	for _, test := range []struct{ policy, prompt, force string }{
		{"optional", "1.5.0", "1.0.0"}, {"prompt", "2.0.1", "1.0.0"}, {"force", "2.0.1", "2.0.1"},
	} {
		t.Run(test.policy, func(t *testing.T) {
			current := baselinePolicy()
			next, err := buildPolicy(current, "2.0.1", test.policy, "https://github.com/owner/repo/releases/tag/v2.0.1", []string{"修复链接"})
			if err != nil || next.LatestVersion != "2.0.1" || next.PromptVersion != test.prompt || next.ForceVersion != test.force || next.Changelog[0] != "修复链接" {
				t.Fatalf("policy=%+v err=%v", next, err)
			}
			if !reflect.DeepEqual(current, baselinePolicy()) { // 候选构造不能修改读取的现有策略。
				t.Fatal("current policy modified")
			}
		})
	}
	for _, test := range []struct {
		latest, candidate string
		allowed           bool
	}{
		{"2.0.0", "1.9.9", false}, {"2.0.0", "2.0.0", true}, {"2.0.0", "2.0.0+build.2", true},
		{"2.0.0", "2.0.0-rc.1", false}, {"2.0.1-rc.2", "2.0.1-rc.10", true}, {"2.0.1-rc.10", "2.0.1-rc.2", false},
	} {
		current := baselinePolicy()
		current.LatestVersion = test.latest
		_, err := buildPolicy(current, test.candidate, "force", "https://github.com/owner/repo/releases", []string{"fix"})
		if (err == nil) != test.allowed {
			t.Errorf("%s -> %s: %v", test.latest, test.candidate, err)
		}
	}
}

func TestPolicyRejectsInvalidInputsWithoutOutputOrFileChanges(t *testing.T) {
	for _, kind := range []string{"downgrade", "bad version", "bad current", "null current", "unknown current", "trailing JSON", "bad policy", "bad URL", "null changes", "empty changes", "bad changes", "blank change"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			current, _ := json.Marshal(baselinePolicy())
			changes := []byte(`["fix"]`)
			candidate, policy, releaseURL := "2.0.1", "optional", "https://github.com/owner/repo/releases/tag/v2.0.1"
			switch kind {
			case "downgrade":
				candidate = "1.0.0"
			case "bad version":
				candidate = "invalid"
			case "bad current":
				current = []byte(`{"latest_version":"1.0.0","prompt_version":"2.0.0","force_version":"1.0.0"}`)
			case "null current":
				current = []byte("null")
			case "unknown current":
				current = []byte(`{"unknown":true}`)
			case "trailing JSON":
				current = append(current, []byte(" {}")...)
			case "bad policy":
				policy = "keep"
			case "bad URL":
				releaseURL = "file:///tmp/download"
			case "null changes":
				changes = []byte("null")
			case "empty changes":
				changes = []byte("[]")
			case "bad changes":
				changes = []byte(`[1]`)
			case "blank change":
				changes = []byte(`[" "]`)
			}
			manifestPath, changesPath := filepath.Join(root, "version.json"), filepath.Join(root, "changes.json")
			if err := os.WriteFile(manifestPath, current, 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(changesPath, changes, 0644); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := run([]string{"--manifest", manifestPath, "--changelog", changesPath, "--version", candidate, "--policy", policy, "--release-url", releaseURL}, &out)
			if err == nil || out.Len() != 0 {
				t.Fatalf("err=%v output=%s", err, out.String())
			}
			after, err := os.ReadFile(manifestPath)
			if err != nil || !bytes.Equal(current, after) {
				t.Fatal("input policy changed")
			}
		})
	}
}

func TestPolicyCLIEmitsOnlyValidatedJSON(t *testing.T) {
	root := t.TempDir()
	manifestPath, changesPath := filepath.Join(root, "version.json"), filepath.Join(root, "changes.json")
	body, _ := json.Marshal(baselinePolicy())
	if err := os.WriteFile(manifestPath, body, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changesPath, []byte(`["中文修复"]`), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"--manifest", manifestPath, "--changelog", changesPath, "--version", "2.0.1", "--policy", "force", "--release-url", "https://github.com/owner/repo/releases/tag/v2.0.1"}, &out); err != nil {
		t.Fatal(err)
	}
	var result version.RemoteManifest
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.ForceVersion != "2.0.1" || result.Changelog[0] != "中文修复" {
		t.Fatalf("output=%s err=%v", out.String(), err)
	}
}
