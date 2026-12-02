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

const maxLogEntries = 8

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
	proxyState   proxy.State
	probeLoading bool
	probeResult  *netclient.ProbeResult

	// 软件自身在线版本自检
	updateLoading bool
	updateResult  *version.CheckResult
	updateErr     string

	// 游戏目录校验与向导状态
	dirValidation gamedir.Result
	dirInput      textinput.Model
	dirCandidates []string
	dirCursor     int

	// 远端补丁仓库检查状态
	checkingRemote bool
	transCheck     *patcher.TranslationCheck
	transErr       string
	modPatchCheck  patcher.ModPatchCheck

	// 主菜单光标
	menuCursor int

	// 接管确认仅对当前任务、当前实例和展示过的文件名有效。
	legacyMods     []string
	legacyTask     string
	legacyScroll   int
	legacyContinue bool

	// 设置页表单状态
	settingField     int // 0: 代理模式, 1: 自定义代理地址, 2: 下载并发线程数, 3: 过滤说明文档, 4: Mod/Config 仓库
	editProxyMode    config.ProxyMode
	customProxyInput textinput.Model
	editThreads      int
	editExcludeDocs  bool
	modRepoInput     textinput.Model

	// 异步任务运行与实时进度流
	busy        bool
	busyTitle   string
	curProgress patcher.StageProgress
	progressCh  chan patcher.StageProgress
	doneCh      chan taskDoneMsg
	cancelTask  context.CancelFunc
	progressBar progress.Model
	spinner     spinner.Model

	// 最近操作日志
	logs []LogEntry
}

// NewModel 初始化 TUI 主模型并根据本地配置决定初始进入目录向导还是主控台。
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

	val := gamedir.Validate(cfg.GameDir)
	candidates := buildDirCandidates(cfg.RecentGameDirs)

	initialScreen := ScreenDashboard
	if !val.Valid {
		initialScreen = ScreenGameDir
		dirIn.Focus()
		// 若当前目录为空且自动扫描到了本地有效 GTNH 实例，预填首个候选项供用户直接确认
		if cfg.GameDir == "" && len(candidates) > 0 {
			dirIn.SetValue(candidates[0])
			val = gamedir.Validate(candidates[0])
		}
	}

	m := Model{
		cfg:              cfg,
		cfgPath:          cfgPath,
		styles:           styles,
		width:            96,
		height:           28,
		screen:           initialScreen,
		prevScreen:       initialScreen,
		proxyState:       pState,
		probeLoading:     true,
		updateLoading:    true,
		dirValidation:    val,
		dirInput:         dirIn,
		dirCandidates:    candidates,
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

	if val.Valid {
		m.cfg.SetGameDir(val.CleanedPath)
		_ = m.cfg.Save(cfgPath)
		m.appendLog("ok", fmt.Sprintf("已加载 GTNH 目录: %s", val.CleanedPath))
	} else {
		m.appendLog("info", "请先指定并验证 GTNH 的 .minecraft 目录位置")
	}

	return m
}

// Init 启动时并发执行：加载动画、在线软件版本检测、代理连通性探测与远端补丁检查。
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.spinner.Tick,
		m.cmdCheckAppUpdate(),
		m.cmdProbeProxy(),
	}
	if m.dirValidation.Valid {
		cmds = append(cmds, m.cmdCheckRemotePatches())
	}
	return tea.Batch(cmds...)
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
