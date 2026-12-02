# Changelog

本项目遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 与 [语义化版本 (SemVer 2.0.0)](https://semver.org/lang/zh-CN/) 规范。

## [Unreleased]

### Changed
- 主菜单调整为 `1` 一键更新、`2` 汉化、`3` Patch；一键更新先完成补丁预检与确认，再更新汉化和 Patch。
- 三种 Patch 模式统一安装六个资源目录；零受管 Mod 集合经过精确名单确认后移除受管 Mod，普通手动 Mod 保留。
- 允许实例内部链接，拒绝越界链接，统一尊重只读文件；不新增整实例备份或回滚。

### Fixed
- 修复 Release 查询失败误装分支、预发布比较、空配置下载、代理绕过规则和下载停滞处理。
- 修复文件名大小写误删、归档包装误判、接管预检过晚及文件替换失败后删除原文件。
- 修复配置和汉化状态读写错误被忽略、过时检查结果覆盖当前状态。
- 修复升级消息抢占任务、退出不等待清理、Ctrl+V 输入和目录页渲染写盘；增加紧凑布局与完整日志查看。
- 修复多目录候选、长代理地址和长更新说明导致操作键不可用，以及日志页返回已解除的强制升级页面。
- 修复内部链接替代包无法完成接管；提前拒绝依赖待删旧 Mod 的保留文件，避免清理后产生断链。
- 发布成功后才更新升级策略和对应日志，补齐四平台构建及 Windows 原生验证。

## [0.2.0] - 2026-12-02

### Added
- 补充四平台下载、配置与实例状态位置、故障排查和发布维护指南；Release 页面从当前版本 Changelog 生成说明。
- 支持 Release 完整清单与逐文件附件，仅下载缺失或变化的补丁文件，并检测同一版本下的本地损坏。
- 默认接入 `GTNH-UCN/GTNH2026-Patch` 补丁仓库。
- 为指定的 24 个手动安装附属 Mod 增加接管确认页，展示命中清单、支持滚动及取消，受管版本同步成功后才删除确认过的旧文件。

### Changed
- 受管 Mod 从 `__yagp__<文件名>.jar` 改为 `<文件名>__yagp__.jar`，避免前缀影响部分 Mod 加载；成功同步后自动清理旧前缀文件。
- 手动安装接管名单新增 `jmsync-build-5-main.1+32e22c89d4.jar`，继续展示命中清单并要求确认，校验替代包后再接管。

### Fixed
- 在线版本检测取消后保留取消状态，避免此前的 404 将中断请求误报为“尚未发布”。
- Release 文件强制校验 SHA-256 和声明大小，GitHub 提供清单摘要时也进行校验；清单无效时明确报错，不回退整包或分支同步，避免错误清单触发清理。
- 分支模式固定提交 Raw 下载并校验 Git Blob SHA-1，拒绝截断文件树；清单及分支模式先暂存、校验全部下载，再安装文件。

## [0.1.0] - 2026-12-01

### Added
- 基于 Go + Charmbracelet (`Bubble Tea` / `Lip Gloss` / `Bubbles`) 完全重写全屏交互式 TUI 客户端，单文件零外部运行时依赖（移除旧版内嵌 `aria2c.exe` / `7zr.exe` 方案），支持 Windows 与 Linux。
- 默认读取系统代理（Windows 注册表 `Internet Settings` 及跨平台 `HTTPS_PROXY`/`HTTP_PROXY` 环境变量），顶栏实时展示代理连接与延迟；**未使用代理（直连模式）时以醒目红色高亮警示**。
- 启动自动检测仓库在线 `version.json`，支持**最新版本号 (`latest_version`) / 提示升级版本号 (`prompt_version`) / 强制升级版本号 (`force_version`)** 三级客户端版本管控。
- 智能识别并校验 GTNH `.minecraft` 目录，兼容 Prism/MultiMC 实例与 PCL2/HMCL 开启版本隔离的场景（选到外层 `.minecraft` 时自动探测并支持一键切换到内层隔离版本目录）。
- 原生多线程 `HTTP Range` 并发分片下载器（默认 8 线程，支持 1~32 线程可调、单分片失败独立重试与 SHA-256 完整性校验），并内置 GitHub API 匿名限流时的免配额 Web 解析回退通道。
- 支持拉取并纯原生解压 [GTNH-UCN/Translation-of-GTNH](https://github.com/GTNH-UCN/Translation-of-GTNH) 最新 `.7z`/`.zip` 汉化包，默认自动过滤根目录说明文档（`看我.md`、`GTNH介绍.txt`）并支持基于 SHA-256 的幂等按需覆盖。
- 内置 `__yagp__` 前缀模组与配置文件增量同步引擎（支持远端 `manifest.json`、Release 压缩包及分支 Git Tree 三种分发形态，远程哈希优先覆盖并自动清理过期的 `__yagp__*` 模组，绝不误删原包与玩家自加模组）。
- 配置 GitHub Actions CI 自动验证与跨平台 Release 自动构建发布流水线。
