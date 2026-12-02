# Yet-Another-GTNH-Patcher (`yagp`)

为 **Minecraft GTNH（GT New Horizons）** 提供汉化与 Mod/Config 补丁更新的终端工具。使用 Go + Bubble Tea 构建，Windows、Linux 均为单文件运行，无需额外安装 Go、Java、`aria2c` 或 `7z` 来运行更新器。

## 下载与运行

前往 [v0.2.0 Release](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/tag/v0.2.0) 下载与你的系统、处理器架构对应的文件：

| 系统 | 架构 | 可执行文件 |
| --- | --- | --- |
| Windows | x64 / amd64，常见 Intel、AMD 电脑 | `yagp-windows-amd64.exe` |
| Windows | ARM64 | `yagp-windows-arm64.exe` |
| Linux | x64 / amd64 | `yagp-linux-amd64` |
| Linux | ARM64 | `yagp-linux-arm64` |

Release 同时提供 ZIP / tar.gz 压缩包和 `SHA256SUMS.txt`。Windows 可以直接运行 `.exe`；建议在 Windows Terminal 或 PowerShell 中启动，以便查看完整界面和错误信息。

```powershell
# Windows PowerShell，在下载文件所在目录运行
.\yagp-windows-amd64.exe

# 也可以直接指定游戏实例目录
.\yagp-windows-amd64.exe --dir "D:\Games\GTNH\.minecraft"
```

```bash
# Linux，以 x64 为例
chmod +x ./yagp-linux-amd64
./yagp-linux-amd64
```

## 第一次使用

1. **关闭游戏并备份重要实例文件。** YAGP 会覆盖补丁源提供的配置，不提供整个实例的备份或事务回滚。
2. **选择实际游戏目录。** 指向包含 `mods/`、`config/` 的 `.minecraft` 或启动器隔离实例目录；误选外层目录时，可按 `Tab` 采纳内层实例建议。
3. **确认代理状态。** 默认读取 Windows 系统代理或 `HTTPS_PROXY` / `HTTP_PROXY` 环境变量。直连会标红；也可以按 `s` 设置 HTTP / SOCKS5 代理。状态旁显示“连接异常”时，先检查代理再更新。
4. **选择更新任务。** 按 `1` 一键更新汉化和 Patch，`2` 单独更新汉化，`3` 单独同步 Patch。检测到名单内的手动附属 Mod 时，先列出文件并请求接管确认，默认取消。

[完整使用指南](./docs/USAGE.md) 说明快捷键、目录选择、配置保存位置及常见问题。

## 主要能力（含未发布修复）

- **Release 逐文件增量同步**：默认补丁源为 [GTNH-UCN/GTNH2026-Patch](https://github.com/GTNH-UCN/GTNH2026-Patch)。按完整清单检查本地哈希，仅下载缺失或变化的文件；同一版本下的本地损坏也会发现并修复。
- **校验后再安装**：清单模式校验 SHA-256 和文件大小，全部变化文件下载、校验通过后才开始安装。清单无效时显示“清单不可用”，停止同步与清理；Release 查询失败不改用分支内容。
- **后缀模组管理**：受管文件采用 `ysmu-3.1__yagp__.jar` 等名称。成功同步后清理旧版受管 Mod 与历史 `__yagp__*.jar` 前缀文件；24 个指定手动附属 Mod 须经确认且替代包安装成功后才接管。其他 Mod 保留。纯配置/资源补丁不含受管 Mod 时，先列出全部待清理受管 Mod 并请求单独确认，默认取消。
- **明确文件边界**：Patch 只安装 `mods/config/scripts/resources/resourcepacks/shaderpacks` 内的资源，不覆盖玩家存档和地图。允许实例内部目录链接，拒绝链接越出实例；只读文件需要修改时明确报错，由玩家解除只读后重试。
- **原生汉化安装**：获取 [Translation-of-GTNH](https://github.com/GTNH-UCN/Translation-of-GTNH) 最新 `.7z` / `.zip`，默认过滤根目录 `看我.md`、`GTNH介绍.txt`，跳过内容未变的磁盘写入。汉化仍按整包下载。
- **可调多线程下载**：默认 8 线程，支持 1–32 线程；服务器支持 Range 且文件足够大时分片并行，小文件使用单流。GitHub API 限流时支持网页查询回退。
- **客户端更新提示**：启动读取 [`version.json`](./version.json)，区分可选、推荐与强制升级。下载新客户端后手动替换程序，不自动替换正在运行的可执行文件。

## 配置与诊断

偏好配置保存于 Windows 的 `%AppData%\yagp\config.json`，Linux 的 `$XDG_CONFIG_HOME/yagp/config.json`（未设置时为 `~/.config/yagp/config.json`）。配置损坏或读取失败时保留原文件并报错，不静默重置为默认值。每个游戏实例另外保存 `.yagp-state.json`，记录已应用的版本；它不是实例备份。主界面按 `l` 可查看本次会话的完整日志。

```powershell
.\yagp-windows-amd64.exe --version
.\yagp-windows-amd64.exe --doctor
```

`--doctor` 输出代理、客户端版本清单、目录校验及汉化仓库诊断，不执行补丁安装。分享诊断结果时可先遮盖个人路径。

## 从源码构建

工具链版本以 [`go.mod`](./go.mod) 为准，目前为 **Go 1.27.4**。普通构建无需 C 编译器；CI 的 `-race` 测试需要支持 CGO 的 C 编译器。

```bash
go test ./...
go vet ./...
go build -o bin/yagp ./cmd/yagp

# Linux / Bash 下交叉编译 Windows x64
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/yagp-windows-amd64.exe ./cmd/yagp
```

## 开发与发布文档

- [使用指南与常见问题](./docs/USAGE.md)
- [架构与模块边界](./docs/ARCHITECTURE.md)
- [客户端版本与补丁协议](./docs/PATCH_SPEC.md)
- [维护者发布流程](./docs/RELEASING.md)
- [更新日志](./CHANGELOG.md)

本项目基于 [MIT License](./LICENSE) 开源，是旧版 `PatchUpdater` 的重新实现。
