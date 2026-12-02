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
    TUI --> Net["internal/netclient (多线程 Range 下载与免配额 Web 回退)"]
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
| `internal/patcher` | 纯 Go `.7z`/`.zip` 解压、根目录说明文件过滤、`.yagp-state.json` 实例版本记录及 `mods/*__yagp__.jar` 后缀受管模组增量同步、旧前缀迁移及手动安装模组确认接管 |
| `internal/tui` | 基于 `Bubble Tea` + `Lip Gloss` 的响应式全屏界面（主控台、目录向导、设置页、升级弹窗与强制升级拦截页） |

## 3. 多线程下载与限流容错机制

1. **GitHub 共享代理防限流**：国内玩家常用的共享代理出口极易耗尽 `api.github.com` 匿名 `60 次/小时` 配额（返回 `HTTP 403`）。`netclient.FetchLatestRelease` 在遇到 `403/429` 时会自动回退请求 `github.com/<owner>/<repo>/releases/latest` 的 `302 Location` 与 `expanded_assets/<tag>` 页面，零 API 配额消耗即可拿到最新 `TagName`、下载直链与官方 `sha256` 摘要。
2. **探测与分片工作队列**：多线程模式先发送 `Range: bytes=0-0`，跟随重定向拿到 CDN 地址与总长度。支持 Range 且文件足够大时，由多个协程（默认最多 8 个）下载不重叠分片并通过 `os.File.WriteAt` 写入；分片失败可重试并回滚进度计数。服务器忽略 Range 时复用完整响应，小文件使用单流；Release 的空文件直接完整 GET，避免首字节探测返回 HTTP 416。存在预期摘要时，校验通过后才重命名替换下载目标。

`internal/version` 接收调用方创建的 `http.Client`，直接请求 Raw/API 端点；它不依赖下载器，也不替换客户端可执行文件。

## 4. Release 增量同步顺序

1. 查询最新 Release，优先读取并校验完整 `manifest.json`。已存在清单但读取或验证失败时，返回“清单不可用”，不绕过清单转用整包或分支。
2. 准备阶段固定完整快照，校验允许目录、路径冲突和分发模式对应的摘要/大小；整包读取条目后预检替代关系。生成手动接管或零 Mod 集合的精确清理确认名单。
3. 比较本地内容，仅将缺失或变化的文件下载到实例内的 `.yagp-modpatch-*` 临时目录。所有变化项校验完成后才进入安装阶段。
4. 确认后进入应用阶段，重读实例状态和批准名单；通过目标同目录临时文件逐个替换，再清理批准范围内的 Mod，最后保存 `.yagp-state.json`。

SHA-256 和大小均一致的文件不下载。版本记录相同也会检查本地内容，能发现缺失或损坏；清单中的 `config/` 文件以远端为准覆盖，不合并玩家配置。

分支模式固定一次提交，用 Git Blob SHA-1 核对内容，也先暂存全部变化项。旧 Release 整包模式与汉化安装在下载完整包后逐项解压覆盖；其失败保护边界与清单模式不同。

## 5. 状态、取消与所有权

- 用户配置记录实例路径、代理与线程等偏好；实例状态记录该目录的汉化和补丁版本，路径见[使用指南](USAGE.md)。两者不保存文件备份。
- 状态写入先生成同目录临时文件，再重命名替换。`.yagp-state.json` 不提供实例锁；同一实例应只由一个更新进程操作。
- 网络下载失败、摘要不符或清单安装前取消时，不进入该清单的文件替换与清理。安装、解压、删除或状态保存阶段失败/取消时，可能保留部分已完成操作，不提供整个实例的事务回滚。
- TUI 的后台任务持有独立上下文与进度通道；进度消息允许丢弃以避免阻塞下载，完成消息由单独通道传回。界面退出先请求取消，等待后台任务和准备对象清理后退出，不能撤销已完成的文件操作。升级消息按任务生命周期延后或先取消；输入校验异步执行，View 不访问磁盘。

## 6. 维护入口

- [远端协议](PATCH_SPEC.md)：客户端升级策略、完整补丁清单、命名和接管规则。
- [发布指南](RELEASING.md)：版本文件、Changelog、标签、产物和发布验收。

## 7. 实例路径与界面检查

`gamedir.ResolveTarget` 解析目标或最近存在的父路径，允许指向实例内部的相对/绝对链接，拒绝越界。patcher 随后以 `os.Root` 操作解析后的根内相对路径，避免仅检查字符串后继续使用不受约束的绝对路径。只读属性不会被自动修改，删除链接仅删除目录项。

远端检查结果携带请求代次，旧目录/来源的响应不能覆盖当前状态。`PreparedModPatch` 跨准备、确认、应用阶段拥有固定快照和临时归档；取消或结束后由持有者 Close。界面缓存仅用于展示，执行汉化前重新查询，Mod 同步仍核验本地内容，不引入持久哈希缓存。
