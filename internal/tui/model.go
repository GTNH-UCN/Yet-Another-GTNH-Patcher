package tui

import (
	"context"
	"fmt"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const maxLogEntries = 200

// LogEntry 表示底部活动日志中的单条状态记录。
type LogEntry struct {
	Time    string
	Level   string // "info" | "ok" | "warn" | "err"
	Message string
}

// Model 为 Yet-Another-GTNH-Patcher 的全屏 TUI 核心状态机。
type Model struct {
	cfg        config.Config
	cfgPath    string
	styles     Styles
	width      int
	height     int
	screen     Screen
	prevScreen Screen

	// 网络与代理状态
	proxyState      proxy.State
	probeLoading    bool
	probeResult     *netclient.ProbeResult
	probeGeneration uint64

	// 软件自身在线版本自检
	updateLoading        bool
	updateResult         *version.CheckResult
	updateErr            string
	updateGeneration     uint64
	initialUpdatePending bool
	pendingUpdatePrompt  bool
	quitRequested        bool
	pendingCleanup       int

	// 游戏目录校验与向导状态
	dirValidation gamedir.Result
	dirInput      textinput.Model
	dirCandidates []string
	dirCursor     int
	confirmedDir  gamedir.Result
	dirGeneration uint64
	dirPending    bool

	// 远端补丁仓库检查状态
	checkingRemote   bool
	transCheck       *patcher.TranslationCheck
	transErr         string
	modPatchCheck    patcher.ModPatchCheck
	modPatchErr      string
	remoteGeneration uint64

	// 主菜单光标
	menuCursor int

	// 删除选择仅对本次准备结果有效；光标等于文件数时位于底部“继续”。
	removalPaths  []string
	removalIgnore []bool
	preparedTask  string
	removalScroll int
	removalCursor int
	prepared      *patcher.PreparedModPatch

	// 设置页表单状态
	settingField     int // 0: 代理模式, 1: 自定义代理地址, 2: 下载并发线程数, 3: 过滤说明文档, 4: Mod/Config 仓库
	editProxyMode    config.ProxyMode
	customProxyInput textinput.Model
	editThreads      int
	editExcludeDocs  bool
	modRepoInput     textinput.Model

	// 异步任务运行与实时进度流
	busy            bool
	busyTitle       string
	taskGeneration  uint64
	taskPhase       string
	cancelRequested bool
	curProgress     patcher.StageProgress
	progressCh      chan patcher.StageProgress
	doneCh          chan taskDoneMsg
	cancelTask      context.CancelFunc
	progressBar     progress.Model
	spinner         spinner.Model

	// 最近操作日志
	logs      []LogEntry
	logScroll int
}

// NewModel 初始化 TUI 状态；目录及在线版本在后台确认后进入对应页面。
func NewModel(cfg config.Config, cfgPath string) Model {
	styles := DefaultStyles()
	pState := proxy.Resolve(cfg.ProxyMode, cfg.CustomProxyURL)

	dirIn := textinput.New()
	dirIn.Placeholder = `例如 D:\GTNH\.minecraft 或 /path/to/.minecraft`
	dirIn.CharLimit = 512
	dirIn.Width = 64
	dirIn.SetValue(cfg.GameDir)

	proxyIn := textinput.New()
	proxyIn.Placeholder = "http://127.0.0.1:7890 或 socks5://127.0.0.1:7890"
	proxyIn.CharLimit = 256
	proxyIn.Width = 48
	proxyIn.SetValue(cfg.CustomProxyURL)

	repoIn := textinput.New()
	repoIn.Placeholder = "GTNH-UCN/GTNH2026-Patch（留空表示暂不启用）"
	repoIn.CharLimit = 128
	repoIn.Width = 48
	repoIn.SetValue(cfg.ModPatchRepo)

	prog := progress.New(
		progress.WithGradient("#0284C7", "#34D399"),
		progress.WithoutPercentage(),
	)
	prog.Width = 56

	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	sp.Style = lipgloss.NewStyle().Foreground(ColorBrand)

	// 目录扫描与权限检查由 Init 的后台命令执行，构造和渲染不访问实例文件。
	initialScreen := ScreenGameDir
	dirIn.Focus()

	m := Model{
		cfg:                  cfg,
		cfgPath:              cfgPath,
		styles:               styles,
		width:                96,
		height:               28,
		screen:               initialScreen,
		prevScreen:           initialScreen,
		proxyState:           pState,
		probeLoading:         true,
		updateLoading:        true,
		dirGeneration:        1,
		dirPending:           true,
		probeGeneration:      1,
		updateGeneration:     1,
		initialUpdatePending: true,
		dirInput:             dirIn,

		modPatchCheck:    patcher.ModPatchCheck{StatusNote: "正在读取配置..."},
		customProxyInput: proxyIn,
		modRepoInput:     repoIn,
		progressBar:      prog,
		spinner:          sp,
	}

	if pState.UsingProxy {
		m.appendLog("info", fmt.Sprintf("已启用代理: %s (%s)", pState.DisplayAddr(), pState.Source))
	} else {
		m.appendLog("warn", "当前未使用代理（直连模式），若连接 GitHub 失败请开启系统代理或按 [s] 设置代理")
	}

	m.appendLog("info", "正在检查游戏目录，可输入实际实例路径")

	return m
}

// Init 并发启动动画、版本检测、代理探测与目录校验；有效目录确认后检查补丁。
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, m.cmdCheckAppUpdate(), m.cmdProbeProxy(), m.cmdInitialDirectory())
}

func (m *Model) appendLog(level, msg string) {
	entry := LogEntry{
		Time:    time.Now().Format("15:04:05"),
		Level:   level,
		Message: msg,
	}
	m.logs = append(m.logs, entry)
	if len(m.logs) > maxLogEntries {
		m.logs = m.logs[len(m.logs)-maxLogEntries:]
	}
}

func buildDirCandidates(recent []string) []string {
	nearby := gamedir.DiscoverNearby(recent...)
	seen := make(map[string]struct{})
	var out []string
	for _, list := range [][]string{recent, nearby} {
		for _, p := range list {
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}
