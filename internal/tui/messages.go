package tui

import (
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
)

// Screen 标识当前 TUI 所处的视图页面。
type Screen int

const (
	ScreenDashboard   Screen = iota // 主控台
	ScreenGameDir                   // 游戏目录选择与合法性校验向导
	ScreenSettings                  // 网络代理、多线程并发数与仓库源设置
	ScreenUpdateModal               // 提示升级/版本详情模态页（可跳过）
	ScreenForceUpdate               // 强制升级拦截页（不可跳过）
	ScreenLegacyMods                // 手动安装附属 Mod 的接管确认页
)

// appUpdateCheckMsg 返回软件自身在线 version.json 的检测结果。
type appUpdateCheckMsg struct {
	result version.CheckResult
	err    error
}

// proxyProbeMsg 返回当前代理/直连到 GitHub API 的连通性探测结果。
type proxyProbeMsg struct {
	probe netclient.ProbeResult
}

// remotePatchCheckMsg 返回汉化包与 Mod/Config 补丁仓库的远端状态。
type remotePatchCheckMsg struct {
	translation    *patcher.TranslationCheck
	translationErr error
	modPatch       patcher.ModPatchCheck
}

// taskProgressMsg 由后台下载/解压协程经通道推送到 Bubble Tea 主循环。
type taskProgressMsg struct {
	progress patcher.StageProgress
}

// taskDoneMsg 表示一次补丁安装或同步任务结束。
type taskDoneMsg struct {
	taskKind string // "translation" | "modpatch" | "all"
	transSt  *patcher.SyncStats
	modSt    *patcher.SyncStats
	err      error
}

// browserOpenedMsg 反馈外部浏览器打开结果。
type browserOpenedMsg struct {
	url string
	err error
}
