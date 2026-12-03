# Yet-Another-GTNH-Patcher (`yagp`)

为 **Minecraft GTNH（GT New Horizons）** 提供汉化与 Mod/Config 补丁更新的终端工具。使用 Go + Bubble Tea 构建，Windows、Linux 均为单文件运行，无需额外安装 Go、Java、`aria2c` 或 `7z` 来运行更新器。

## 下载与运行

前往 [v2.0.1 Release](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/tag/v2.0.1) 下载与你的系统、处理器架构对应的文件：

| 系统 | 架构 | 可执行文件 |
| --- | --- | --- |
| Windows | x64 / amd64，常见 Intel、AMD 电脑 | `yagp-v2.0.1-windows-amd64.exe` |
| Windows | ARM64 | `yagp-v2.0.1-windows-arm64.exe` |
| Linux | x64 / amd64 | `yagp-v2.0.1-linux-amd64` |
| Linux | ARM64 | `yagp-v2.0.1-linux-arm64` |

Release 同时提供 ZIP / tar.gz 压缩包和 `yagp-v2.0.1-SHA256SUMS.txt`。Windows 可以直接运行 `.exe`；建议在 Windows Terminal 或 PowerShell 中启动，以便查看完整界面和错误信息。

```powershell
# Windows PowerShell，在下载文件所在目录运行
.\yagp-v2.0.1-windows-amd64.exe

# 也可以直接指定游戏实例目录
.\yagp-v2.0.1-windows-amd64.exe --dir "D:\Games\GTNH\.minecraft"
```

```bash
# Linux，以 x64 为例
chmod +x ./yagp-v2.0.1-linux-amd64
./yagp-v2.0.1-linux-amd64
```

## 第一次使用

1. **关闭游戏并备份重要实例文件。** YAGP 会覆盖补丁源提供的配置；Patch 在改动前备份相关文件，但不备份整个实例、不自动回滚。
2. **选择实际游戏目录。** 指向包含 `mods/`、`config/` 的 `.minecraft` 或启动器隔离实例目录；误选外层目录时，可按 `Tab` 采纳内层实例建议。
3. **确认代理状态。** 默认读取 Windows 系统代理或 `HTTPS_PROXY` / `HTTP_PROXY` 环境变量。直连会标红；也可以按 `s` 设置 HTTP / SOCKS5 代理。状态旁显示“连接异常”时，先检查代理再更新。
4. **选择更新任务。** 按 `1` 一键更新汉化和 Patch，`2` 单独更新汉化，`3` 单独同步 Patch。清单外文件会逐项列出，默认删除，可改为忽略；默认焦点在“继续”，按 Esc 取消。

2.0 按专用客户端的完整清单管理 `mods/`。清单外的原包 Mod、自装 Mod，以及子目录中的资源和缓存都会进入删除选择；需要保留的内容须选择忽略。升级或降级 Mod 时，应删除旧版，避免同时加载两个版本。

[完整使用指南](./docs/USAGE.md) 说明快捷键、忽略规则、备份恢复、目录选择及常见问题。

## 主要能力

- **完整清单增量同步**：默认源为 [GTNH-UCN/GTNH2026-Patch](https://github.com/GTNH-UCN/GTNH2026-Patch)。从 main 固定提交读取 `manifest.json`，按 SHA-256 和大小仅下载缺失或变化文件；同版本损坏也会修复。
- **管理原包与附属 Mod**：文件名不再要求 `__yagp__` 后缀。递归还原 Mod、库、ZIP、音效及清单声明的空目录。
- **逐项删除或忽略**：`mods/` 下清单外文件默认列为删除，可逐项忽略。选择保存到 `mods/.yagcignore`，以后不再重复询问；忽略不代表兼容性检查通过。
- **校验、备份后应用**：全部变化项下载校验通过，再备份将被覆盖或删除的文件。备份和操作记录位于 `.yagp-backups/`，供手动恢复；不提供自动回滚。
- **明确文件边界**：Patch 仅安装 `mods/config/scripts/resources/resourcepacks/shaderpacks` 内的资源，不覆盖存档和地图。只有 `mods/` 内的清单外文件参与清理。保留安全的实例内部链接，拒绝越界、循环和破坏保留文件的清理操作。
- **原生汉化安装**：获取 [Translation-of-GTNH](https://github.com/GTNH-UCN/Translation-of-GTNH) 最新 `.7z` / `.zip`，过滤根目录说明文件并跳过未变化的磁盘写入。汉化仍按整包下载，不纳入 Patch 备份。
- **代理与多线程下载**：默认 8 线程，支持 1–32 线程；大文件按服务器 Range 支持分片，下载停滞会明确报错。
- **客户端更新提示**：启动读取 [`version.json`](./version.json)，区分可选、推荐与强制升级；新程序需手动替换。

## 配置与诊断

偏好配置保存于 Windows 的 `%AppData%\yagp\config.json`，Linux 的 `$XDG_CONFIG_HOME/yagp/config.json`（未设置时为 `~/.config/yagp/config.json`）。配置损坏或读取失败时保留原文件并报错，不静默重置为默认值。每个游戏实例另外保存 `.yagp-state.json`，记录已应用的版本；它不是实例备份。主界面按 `l` 可查看本次会话的完整日志。

```powershell
.\yagp-v2.0.1-windows-amd64.exe --version
.\yagp-v2.0.1-windows-amd64.exe --doctor
```

`--doctor` 输出代理、客户端版本清单、目录/状态校验及汉化和 Patch 仓库诊断，不执行补丁安装。分享诊断结果时可先遮盖个人路径。

## 从源码构建

工具链版本以 [`go.mod`](./go.mod) 为准，目前为 **Go 1.27.4**。普通构建无需 C 编译器；CI 的 `-race` 测试需要支持 CGO 的 C 编译器。

```bash
go test ./...
go vet ./...
go build -o bin/yagp ./cmd/yagp

# Linux / Bash 下交叉编译 Windows x64
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/yagp-v2.0.1-windows-amd64.exe ./cmd/yagp
```

## 开发与发布文档

- [使用指南与常见问题](./docs/USAGE.md)
- [架构与模块边界](./docs/ARCHITECTURE.md)
- [客户端版本与补丁协议](./docs/PATCH_SPEC.md)
- [维护者发布流程](./docs/RELEASING.md)
- [更新日志](./CHANGELOG.md)
- [2.0 只读评审交接](./docs/REVIEW_2.0.md)

本项目基于 [MIT License](./LICENSE) 开源，是旧版 `PatchUpdater` 的重新实现。
