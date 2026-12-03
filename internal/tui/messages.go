package tui

import (
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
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
	ScreenLogs                      // 完整活动日志，可滚动查看长错误
	ScreenModRemoval                // 清单外 Mod 文件的删除/忽略选择页
)

// appUpdateCheckMsg 返回软件自身在线 version.json 的检测结果。
type appUpdateCheckMsg struct {
	generation uint64
	result     version.CheckResult
	err        error
}

// proxyProbeMsg 返回当前代理/直连到 GitHub API 的连通性探测结果。
type proxyProbeMsg struct {
	generation uint64
	probe      netclient.ProbeResult
}

// remotePatchCheckMsg 返回汉化包与 Mod/Config 补丁仓库的远端状态。
type remotePatchCheckMsg struct {
	generation     uint64
	modPatchErr    error
	translation    *patcher.TranslationCheck
	translationErr error
	modPatch       patcher.ModPatchCheck
}

// taskProgressMsg 由后台下载/解压协程经通道推送到 Bubble Tea 主循环。
type taskProgressMsg struct {
	generation uint64
	progress   patcher.StageProgress
}

// taskDoneMsg 表示一次补丁安装或同步任务结束。
type taskDoneMsg struct {
	generation    uint64
	prepared      *patcher.PreparedModPatch
	taskKind      string // "translation" | "modpatch" | "all"
	transSt       *patcher.SyncStats
	transComplete bool
	modSt         *patcher.SyncStats
	err           error
}

// browserOpenedMsg 反馈外部浏览器打开结果。
type browserOpenedMsg struct {
	url string
	err error
}

// 目录结果必须与当前输入代次一致；confirm 仅代表明确提交的验证。
type dirDebounceMsg struct {
	generation uint64
	path       string
}
type dirValidationMsg struct {
	generation uint64
	result     gamedir.Result
	confirm    bool
	initial    bool
	candidates []string
}
type preparedClosedMsg struct{ err error }
