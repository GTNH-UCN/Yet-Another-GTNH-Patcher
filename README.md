# Yet-Another-GTNH-Patcher (`yagp`)

专为 **Minecraft GTNH (GT New Horizons)** 整合包打造的跨平台终端图形化（TUI）汉化与增量补丁更新工具。

作为旧版 `PatchUpdater` 的完全重写版本，`yagp` 采用 **Go + Charmbracelet (`Bubble Tea` / `Lip Gloss`)** 构建，单文件零外部依赖（无需附带 `aria2c.exe` 或 `7zr.exe`），兼具精致清爽的全屏交互体验与高速稳定的同步能力。

---

## 核心特性

- **简洁精致的全屏 TUI**：支持键盘方向键与数字键快捷操作，适配 Windows Terminal、PowerShell、命令提示符及 Linux 终端（自动设置 Windows 控制台 `UTF-8` 编码防乱码）。
- **系统代理自动识别与直连醒目告警**：
  - 默认自动读取系统代理（Windows 注册表 `Internet Settings` 系统代理及跨平台 `HTTPS_PROXY` / `HTTP_PROXY` / `ALL_PROXY` 环境变量），同时支持软件内手动指定 `http` / `socks5` 代理。
  - 顶栏实时展示代理状态与 GitHub 连通延迟；**若当前未使用代理（处于直连状态），界面顶栏与提示横幅将以醒目红色标出**。
- **原生多线程高速下载 + 防 API 限流**：
  - 内置多线程 `HTTP Range` 动态分片并发下载引擎（默认 8 线程，可在设置中调整 1~32 线程），支持单分片失败独立重试与整包 `SHA-256` 校验。
  - 当共享代理节点触发 GitHub REST API 匿名配额限流（`HTTP 403`）时，自动无缝切换至免配额 Web 解析通道。
- **智能 `.minecraft` 目录合法性校验**：
  - 支持标准 `.minecraft` 目录、Prism / MultiMC 实例目录以及 **PCL2 / HMCL 版本隔离目录**。
  - 若误选启动器外层目录或开启版本隔离的外层 `.minecraft`，自动探测内层 GTNH 实例并支持按 `Tab` 一键定位。
- **GTNH 汉化包纯原生覆盖更新**：
  - 自动拉取 [GTNH-UCN/Translation-of-GTNH](https://github.com/GTNH-UCN/Translation-of-GTNH) 最新 Release（原生解码 `.7z` / `.zip`），默认过滤根目录说明文件（`看我.md`、`GTNH介绍.txt`），并基于 `SHA-256` 跳过未变更文件的重复磁盘写入。
- **`__yagp__` 模组与配置增量同步**：
  - 默认从 [GTNH-UCN/GTNH2026-Patch](https://github.com/GTNH-UCN/GTNH2026-Patch) 获取补丁，支持仓库默认分支及 Release 分发；根据文件名与哈希增量更新 `mods/*__yagp__.jar` 和配置（标记位于 `.jar` 扩展名前，如 `ysmu-3.1__yagp__.jar`）。
  - 优先读取 Release 的 `manifest.json`，仅下载缺失或变化的单个文件，并校验 SHA-256 和大小；再次同步未变化的实例不下载文件内容，同一 Release 下的本地损坏也会检测并修复。全部下载校验通过后才开始安装。
  - Release 已提供清单但清单损坏、下载失败或内容不合法时，明确显示“清单不可用”并停止；没有清单的旧 Release 仍兼容整包下载。
  - 检测到指定的 24 个旧版手动安装附属 Mod 时，列出实际命中文件并请求接管确认。默认选中取消；只有确认且受管版本安装成功后，才删除对应旧文件。名单包含 `jmsync-build-5-main.1+32e22c89d4.jar`，其他 Mod 保留。
  - 旧版 `mods/__yagp__*.jar` 前缀文件会在后缀补丁成功同步后自动清理，避免新旧受管文件重复加载。
- **客户端在线三级版本管控**：
  - 启动自动检测仓库 [`version.json`](./version.json)，支持**最新版本号 / 提示升级版本号 / 强制升级版本号**三级升级引导与拦截。

---

## 快速使用

### 1. 下载运行
前往 [Releases](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases) 页面下载对应系统版本：
- **Windows (x64)**：下载 `yagp-windows-amd64.exe`，双击或在终端中直接运行。
- **Linux (x64)**：下载 `yagp-linux-amd64`，赋予执行权限 `chmod +x yagp-linux-amd64` 后运行。

### 2. 操作流程
1. **指定游戏目录**：首次进入（或目录无效时）自动打开目录向导，粘贴 `.minecraft` 路径（支持带引号粘贴，版本隔离包可按 `Tab` 自动定位内层实例），按 `Enter` 验证保存。
2. **确认代理状态**：查看右上角状态徽章——绿色 `● 代理已连接` 表示已走代理；红色 `▲ 直连模式（未使用代理）` 表示未检测到代理，可开启系统代理后按 `r` 刷新，或按 `s` 手动填写代理地址。
3. **一键打补丁**：在主界面按 `1` 多线程拉取并覆盖最新汉化包；按 `2` 同步默认补丁源的 Mod/Config，按 `3` 更新汉化和补丁。执行 `2` 或 `3` 时，如检测到旧版附属 Mod，会显示接管确认页；按 `Y` 继续，按 `N` / `Esc` 取消，长列表可用方向键或 `PgUp` / `PgDn` 滚动。
4. **补丁源设置**：可在 `[s] 设置` 中指定其他 `owner/repo`，留空停用。旧配置缺少补丁源字段时自动采用默认仓库，已有自定义仓库保持不变。

### 3. 命令行辅助参数

```bash
# 查看版本号与构建元数据
yagp --version

# 指定目标游戏目录启动 TUI
yagp --dir "D:\Games\GTNH\.minecraft"

# 运行非交互式网络代理、版本自检与远端仓库连通性诊断
yagp --doctor
```

---

## 从源码构建

环境要求：**Go 1.27.4+**（以 `go.mod` 为准，无需 CGO 或 C 编译器）。

```bash
# 运行全部单元测试（含 version.json 规范校验）
go test -v ./...

# 构建当前平台可执行文件
go build -o bin/yagp ./cmd/yagp

# 在任意平台交叉编译 Windows x64 单文件 .exe
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/yagp-windows-amd64.exe ./cmd/yagp
```

---

## 文档索引与版本发布管理

- [架构设计说明 (`docs/ARCHITECTURE.md`)](./docs/ARCHITECTURE.md)
- [在线版本控制与 `__yagp__` 补丁仓库规范 (`docs/PATCH_SPEC.md`)](./docs/PATCH_SPEC.md)
- [版本变更日志 (`CHANGELOG.md`)](./CHANGELOG.md)
- **自动发布流程**：推送 `v*` 标签（如 `git tag v0.1.0 && git push origin v0.1.0`）或在 GitHub Actions 页面手动触发 `Release` 工作流，即可自动完成测试、多平台交叉编译、SHA-256 清单生成与 GitHub Release 发布。

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。
