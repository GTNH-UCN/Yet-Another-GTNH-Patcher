package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
)

func TestDirectModeRendersRedWarningAndForceUpdateIntercepts(t *testing.T) {
	cfg := config.Default()
	cfg.ProxyMode = config.ProxyModeDirect

	m := NewModel(cfg, filepath.Join(t.TempDir(), "config.json"))
	view := m.View()

	if !strings.Contains(view, "直连模式（未使用代理）") {
		t.Fatalf("expected direct mode warning in TUI view, got:\n%s", view)
	}

	// 模拟收到强制升级消息，验证立即切入强制升级拦截界面
	nextModel, _ := m.Update(appUpdateCheckMsg{
		result: version.CheckResult{
			CurrentVersion: "0.1.0",
			Level:          version.UpdateForce,
			Manifest: version.RemoteManifest{
				LatestVersion: "0.3.0",
				PromptVersion: "0.2.0",
				ForceVersion:  "0.2.0",
				ReleaseURL:    "https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases",
				Changelog:     []string{"重大补丁协议升级"},
			},
		},
	})
	forced := nextModel.(Model)
	if forced.screen != ScreenForceUpdate {
		t.Fatalf("expected ScreenForceUpdate, got %v", forced.screen)
	}
	forcedView := forced.View()
	if !strings.Contains(forcedView, "需要强制升级客户端版本") {
		t.Fatalf("expected force update banner in view, got:\n%s", forcedView)
	}
}
