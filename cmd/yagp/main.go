package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/tui"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	initConsoleUTF8()

	var (
		showVer bool
		doctor  bool
		dirFlag string
	)
	flag.BoolVar(&showVer, "version", false, "输出版本与构建信息")
	flag.BoolVar(&showVer, "v", false, "输出版本与构建信息（简写）")
	flag.BoolVar(&doctor, "doctor", false, "运行非交互式网络代理、版本清单与游戏目录诊断")
	flag.StringVar(&dirFlag, "dir", "", "指定目标 GTNH .minecraft 游戏目录")
	flag.Parse()

	if showVer {
		fmt.Printf("yagp v%s (commit: %s, built: %s)\n", version.Version, version.Commit, version.BuildTime)
		return
	}

	cfgPath, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "定位用户配置目录失败: %v\n", err)
		os.Exit(1)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取配置失败 (%s): %v\n原配置已保留，请修正后重试。\n", cfgPath, err)
		os.Exit(1)
	}
	if dirFlag != "" {
		cfg.SetGameDir(gamedir.SanitizeInput(dirFlag))
	}

	if doctor {
		runDoctor(cfg, cfgPath)
		return
	}

	model := tui.NewModel(cfg, cfgPath)
	program := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := program.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "运行界面异常退出: %v\n", err)
		os.Exit(1)
	}
}

func runDoctor(cfg config.Config, cfgPath string) {
	fmt.Printf("=== Yet-Another-GTNH-Patcher 诊断报告 (v%s) ===\n", version.Version)
	fmt.Printf("配置文件: %s\n", cfgPath)
	fmt.Printf("下载并发: %d 线程\n", cfg.DownloadThreads)

	pState := proxy.Resolve(cfg.ProxyMode, cfg.CustomProxyURL)
	if pState.UsingProxy {
		fmt.Printf("代理状态: 已启用代理 -> %s (%s)\n", pState.DisplayAddr(), pState.Source)
	} else {
		fmt.Printf("代理状态: [直连告警] 未使用代理 (%s)\n", pState.Source)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	probe := netclient.ProbeGitHub(ctx, pState)
	if probe.Reachable {
		fmt.Printf("网络连通: GitHub API 可达 (延迟 %dms, 剩余匿名配额 %d)\n", probe.Latency.Milliseconds(), probe.RateRemaining)
	} else {
		fmt.Printf("网络连通: GitHub API 不可达 (%s)\n", probe.ErrMessage)
	}

	client := netclient.NewHTTPClient(pState, 12*time.Second)
	upRes, upErr := version.CheckRemote(ctx, client, cfg.AppRepo, "main")
	if upErr != nil {
		fmt.Printf("版本自检: 检测失败 (%v)\n", upErr)
	} else if upRes.Unpublished {
		fmt.Printf("版本自检: 本地 v%s（远端仓库尚未推送首个 version.json）\n", version.Version)
	} else {
		fmt.Printf("版本自检: 本地 v%s / 远端最新 v%s (等级=%d)\n", upRes.CurrentVersion, upRes.Manifest.LatestVersion, upRes.Level)
	}

	if cfg.GameDir != "" {
		val := gamedir.Validate(cfg.GameDir)
		cfg.GameDir = val.CleanedPath
		fmt.Printf("目录校验: valid=%v | %s (%s)\n", val.Valid, val.CleanedPath, val.Summary)
	} else {
		fmt.Println("目录校验: 尚未设置游戏目录")
	}

	tChk, tErr := patcher.CheckTranslation(ctx, client, cfg.TranslationRepo, cfg.GameDir)
	if tErr != nil {
		fmt.Printf("汉化仓库: 查询失败 (%v)\n", tErr)
	} else {
		size := "大小未知"
		if tChk.Asset.Size >= 0 {
			size = fmt.Sprintf("%d bytes", tChk.Asset.Size)
		}
		fmt.Printf("汉化仓库: 最新 Release %s | 附件 %s (%s)\n", tChk.RemoteRelease.TagName, tChk.Asset.Name, size)
	}
}
