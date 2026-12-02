package gamedir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateStandardAndVersionIsolatedGTNH(t *testing.T) {
	root := t.TempDir()

	// 1. 标准 .minecraft GTNH 目录
	stdMC := filepath.Join(root, "standard", ".minecraft")
	mustMkdirAll(t, filepath.Join(stdMC, "config", "GregTech"))
	mustMkdirAll(t, filepath.Join(stdMC, "mods"))
	mustWrite(t, filepath.Join(stdMC, "mods", "gregtech-5.09.50.jar"), "jar")

	res := Validate(`"` + stdMC + `"`)
	if !res.Valid || res.Kind != KindGTNHVerified {
		t.Fatalf("expected standard GTNH .minecraft to pass: %+v", res)
	}

	// 2. PCL2 / HMCL 开启版本隔离：外层 .minecraft 仅有空 mods/config，真正实例在 versions/GTNH-2.8.0
	isoOuter := filepath.Join(root, "pcl", ".minecraft")
	isoInner := filepath.Join(isoOuter, "versions", "GTNH-2.8.0")
	mustMkdirAll(t, filepath.Join(isoOuter, "mods"))
	mustMkdirAll(t, filepath.Join(isoOuter, "config"))
	mustMkdirAll(t, filepath.Join(isoInner, "config", "txloader"))
	mustMkdirAll(t, filepath.Join(isoInner, "mods"))

	outerRes := Validate(isoOuter)
	if outerRes.Valid || outerRes.Kind != KindLauncherOuter || len(outerRes.Suggestions) == 0 {
		t.Fatalf("expected outer PCL .minecraft to redirect to inner version dir: %+v", outerRes)
	}
	if outerRes.Suggestions[0] != isoInner {
		t.Fatalf("expected suggestion %q, got %q", isoInner, outerRes.Suggestions[0])
	}

	innerRes := Validate(outerRes.Suggestions[0])
	if !innerRes.Valid || innerRes.Kind != KindGTNHVerified {
		t.Fatalf("expected inner isolated version dir to pass: %+v", innerRes)
	}
}

func mustMkdirAll(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p, content string) {
	t.Helper()
	mustMkdirAll(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
