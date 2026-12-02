# 架构设计说明 (Architecture)

## 1. 设计目标

`Yet-Another-GTNH-Patcher` (`yagp`) 旨在替代早期基于嵌入式外部工具（`aria2c.exe` + `7zr.exe`）与日期猜测 URL 的旧版 `PatchUpdater`，提供：

1. **零外部二进制依赖**：单文件静态编译分发（Windows `.exe` 与 Linux 原生可执行文件），纯原生实现多线程 `HTTP Range` 下载与 `.7z` / `.zip` 解压。
2. **透明可观测的网络代理链路**：默认继承操作系统代理配置，实时测量连通延迟；当未启用代理（直连）时在顶栏与横幅**醒目红色标出**。
3. **安全精准的实例与补丁管理**：防路径穿越（ZipSlip）、防选错启动器外层目录、SHA-256 校验与 `__yagp__` 命名空间隔离的增量同步。

## 2. 模块划分

```mermaid
flowchart TD
    Main["cmd/yagp (CLI & 控制台 UTF-8 初始化)"] --> TUI["internal/tui (Bubble Tea 全屏状态机与视图)"]
    TUI --> Config["internal/config (用户偏好与历史路径持久化)"]
    TUI --> Ver["internal/version (SemVer 与在线 version.json 三级升级策略)"]
    TUI --> Proxy["internal/proxy (Windows 注册表 / 环境变量 / 手动代理检测)"]
    TUI --> GameDir["internal/gamedir (.minecraft 与版本隔离目录智能校验)"]
    TUI --> Patcher["internal/patcher (汉化包覆盖与 __yagp__ 增量同步引擎)"]
    Ver --> Net["internal/netclient (多线程 Range 下载与免配额 Web 回退)"]
    Patcher --> Net
    Net --> Proxy
```

| 包路径 | 职责边界 |
| :--- | :--- |
| `cmd/yagp` | 程序入口、Windows 控制台 UTF-8 (`CP65001`) 初始化、`--version` / `--doctor` / `--dir` 命令行参数处理 |
| `internal/config` | 读写用户配置目录（Windows `%AppData%\yagp\config.json`、Linux `~/.config/yagp/config.json`），兼容读取旧版 `GTNHDir` 环境变量 |
| `internal/version` | 语义化版本解析比较、启动拉取 `version.json` 并计算 `UpdateNone / UpdateOptional / UpdatePrompt / UpdateForce` |
| `internal/proxy` | Windows `HKCU\...\Internet Settings` 注册表代理与 `ProxyOverride` 绕过规则解析、跨平台环境变量代理解析、凭据脱敏展示 |
| `internal/netclient` | 高并发 HTTP 连接池、GitHub Release 查询（REST API + 共享节点 403 限流时自动切换 Web `expanded_assets` 免配额解析）、多线程动态分片 `Range` 下载、单分片重试回滚与 SHA-256 校验 |
| `internal/gamedir` | 校验标准 `.minecraft`、Prism/MultiMC 实例与 PCL2/HMCL 版本隔离目录；选到外层启动器目录时自动给出内层实例一键跳转建议 |
| `internal/patcher` | 纯 Go `.7z`/`.zip` 解压、根目录说明文件过滤、`.yagp-state.json` 本地状态锁及 `mods/*__yagp__.jar` 后缀受管模组增量同步、旧前缀迁移及手动安装模组确认接管 |
| `internal/tui` | 基于 `Bubble Tea` + `Lip Gloss` 的响应式全屏界面（主控台、目录向导、设置页、升级弹窗与强制升级拦截页） |

## 3. 多线程下载与限流容错机制

1. **GitHub 共享代理防限流**：国内玩家常用的共享代理出口极易耗尽 `api.github.com` 匿名 `60 次/小时` 配额（返回 `HTTP 403`）。`netclient.FetchLatestRelease` 在遇到 `403/429` 时会自动回退请求 `github.com/<owner>/<repo>/releases/latest` 的 `302 Location` 与 `expanded_assets/<tag>` 页面，零 API 配额消耗即可拿到最新 `TagName`、下载直链与官方 `sha256` 摘要。
2. **单次探测 + 动态分片工作队列**：`DownloadAsset` 首先发送 `Range: bytes=0-0` 跟随重定向拿到最终 CDN 签名直链与 `Content-Range` 总长度；随后由 `N` 个并发协程（默认 8 线程）从分片队列中竞争拉取 `[start, end]` 数据块并通过 `os.File.WriteAt` 无锁并行落盘；任意单分片超时或错误可独立重试 3 次并精确回滚进度计数，全部完成后统一校验整包 SHA-256 并原子重命名替换目标文件。
