# 客户端发布指南

客户端仓库为 `GTNH-UCN/Yet-Another-GTNH-Patcher`。补丁资源及 main 清单校验由独立的 `GTNH-UCN/GTNH2026-Patch` 仓库维护，两者不共用版本号或发布标签。

## 发布前准备

1. 确认目标工作区的 `git status --short --branch`、远端状态和完整差异，保留无关工作；不得覆盖现有标签。
2. 更新 `internal/version/version.go` 中的默认 `Version`，并在 `CHANGELOG.md` 为新版本增加 `## [版本号] - YYYY-MM-DD` 节。至少包含一条变更列表；Release 工作流会提取这一节作为发布说明，缺失时停止发布。
3. 准备 `version.json` 的最新版本及升级策略，在 Release 附件发布并验证可下载后再推送，保持 `force_version <= prompt_version <= latest_version`。只将不再兼容的旧客户端纳入强制升级，普通功能升级使用推荐或可选升级。
4. 核对 README、[使用指南](USAGE.md)、[架构](ARCHITECTURE.md) 和[协议](PATCH_SPEC.md)，特别是下载文件名、状态位置与失败保护范围。

客户端只检查版本并打开下载页，不自动替换自身。Release 发布与升级策略是两个独立步骤，当前状态见文末。

## 验证与提交

Go 版本以 `go.mod` 为准。普通构建不需要 CGO；`-race` 需要支持的宿主平台及 C 编译器。

```bash
gofmt -l .
go vet ./...
go test -race ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o bin/yagp-v2.0.1-windows-amd64.exe ./cmd/yagp
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -o bin/yagp-v2.0.1-windows-arm64.exe ./cmd/yagp
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/yagp-v2.0.1-linux-amd64 ./cmd/yagp
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o bin/yagp-v2.0.1-linux-arm64 ./cmd/yagp
git diff --check
```

上述环境变量写法适用于 Bash；PowerShell 使用 `$env:GOOS`、`$env:GOARCH`、`$env:CGO_ENABLED`。本机缺少 C 编译器时可先运行 `go test ./...`，并明确记录竞态检测缺口；GitHub 的 CI 和 Release 工作流仍会执行 `-race`。

通过检查后，使用维护者身份提交。发布应指向已提交且工作区干净的目标，不将临时下载或构建缓存提交到仓库。

## 标签发布

下列命令仅用于已经审阅并获准发布、尚未存在该标签的版本。示例展示 2.0.1 的发布形式；执行前核实标签尚不存在，不得覆盖或移动已公开标签。签名配置沿用维护者身份。

```bash
git push origin main
git tag -s v2.0.1 -m "YAGP v2.0.1"
git push origin refs/tags/v2.0.1
```

`v*` 标签触发 `Release` 工作流：解析标签为固定提交 SHA → 检查是否已公开 → 在同一 SHA 上运行 Windows 测试、Linux 静态及竞态检查 → 提取版本 Changelog → 构建四平台文件及 `yagp-<标签>-SHA256SUMS.txt` → 再检查公开状态 → 上传全部附件至 draft → 成功后公开 Release。同一标签的工作流串行执行；任一步失败应先调查日志，不移动标签或覆盖已公开产物。

仅推送 `main` 会触发 CI，不发布客户端。手动工作流必须填写已经存在且尚未公开发布的标签；构建与 Windows 测试均使用解析出的标签 SHA，不使用手动选择的分支 HEAD。公开状态检查只允许 404（尚不存在）或有效 draft，其他网络/API 错误均停止发布。未完成的 draft 可重试；已经公开的 Release 禁止重发。

`version_policy=keep` 不修改 `version.json`；`optional/prompt/force` 在附件公开后更新 main 的版本策略和当前更新日志。`cmd/release-policy` 读取当前策略及变更条目 JSON，只向 stdout 输出校验后的候选；复用客户端 SemVer 和三档策略校验，禁止降低 `latest_version`。工作流发布前预检一次，发布后再次读取最新 main 校验，推送遇到并发更新会失败，不强推覆盖。

Release 已公开后若策略更新失败，保留产物，通过单独审阅的 `version.json` 提交完成策略调整。不能为了补改策略而重跑公开版本的发布工作流。本地测试不等于完成一次发布；v2.0.1 的实际发布验证见文末。

## 发布验收

- 标签指向预期提交，Release 的版本号与 Changelog 一致，工作流成功，发布为正式版本。
- 所有附件名称必须包含完整版本标签，压缩包内的可执行文件与独立附件同名，例如 `yagp-v2.0.1-windows-amd64.exe`。校验清单为 `yagp-v2.0.1-SHA256SUMS.txt`，只列出本次八个产物。
- 共九个附件：Windows/Linux × amd64/arm64 的四个可执行文件、四个压缩包，以及 `yagp-<标签>-SHA256SUMS.txt`。GitHub 自动提供的 Source code 下载不计入附件。
- 从 Release 下载对应可执行文件和校验清单，核对 SHA-256。Linux 可使用 `sha256sum`，PowerShell 可使用 `Get-FileHash -Algorithm SHA256`。
- 在匹配的系统上运行 `--version`，核对版本号、目标提交及构建时间；交叉构建不代替 Windows 或 ARM64 实机体验验证。
- 查询公开 `version.json`，核对三档策略和下载页面；旧版升级提示应指向可下载的新 Release。

更新客户端只替换可执行文件；不删除用户配置、`.yagp-state.json` 或游戏资源。Patch 失败可按实例 `.yagp-backups/` 的记录手动恢复相关文件；汉化及整个实例恢复仍需要玩家自己的备份，客户端 Release 不包含游戏文件备份。

CI 与 Release 均运行 Windows 原生测试，覆盖链接、只读文件与大小写行为；Linux 执行竞态测试。CI 与 Release 都构建 Windows/Linux × amd64/arm64 四个目标。

## 2.0 协议切换

先联合验证客户端与完整 Patch 清单，随后推送 Patch main（包括由自动 Release 改为仅校验的工作流），保留现有旧 Release。再推送客户端 main 和 v2.0.0 标签，等待四平台产物、Windows 原生测试及 Linux 检查完成。验证发布下载和新版 Patch 同步后，使用维护者身份单独提交 version.json 的强制升级策略。不得在可下载产物就绪前提高最低版本。

Patch 的清单生成、空目录声明和验证命令以独立仓库 README 为准。只发布 main 的清单与资源，不再上传逐文件 Release 附件。

## 2.0.0 发布交接快照

以下为 2026-12-03 的交接快照，后续以远端 Release、工作流及 `version.json` 为准：

- 客户端提交 `9365e2348572c311816440ae6cf42f90833a01fb` 已推送，签名标签 `v2.0.0` 指向该提交；[CI](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47027290168) 和 [Release 工作流](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47033732294) 均成功。
- [v2.0.0 Release](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/tag/v2.0.0) 已公开，共九个附件；复核已经由代理下载核验，清单与八个产物均匹配 API digest，八个产物同时匹配 `SHA256SUMS.txt`，四个压缩包内二进制与独立附件一致。四平台公开二进制的实机运行及游戏验收仍未完成。
- `version.json` 的 latest、prompt、force 均仍为 `1.0.0`，下载地址仍指向 v1.0.0。强制升级到 2.0.0 的步骤已暂停，不因 Release 自动完成而恢复执行。
- Patch 最新提交及 Mod 调整见[Patch 仓库说明](https://github.com/GTNH-UCN/GTNH2026-Patch)。旧 Patch Release `build-3-1` 保持原样，旧客户端不会同步新版 main 清单。

评审后的修补目前仅在本地，尚未推送、发布或提高升级门槛，不能视为已包含在 v2.0.0 中。后续修补需要新的版本和标签，不覆盖现有公开版本。恢复发布及升级策略操作前须另行确认授权；复核结论、修补证据与剩余验证见 [2.0 评审交接](REVIEW_2.0.md)。


## 2.0.1 发布安排（2026-12-03）

用户已运行本地预览包并确认跑通，授权发布 v2.0.1 及强制升级；随后追加附件统一带版本号、按 1.0 → 2.0.1 编写更新日志、移除旧 Mod 管理兼容残留。先完成这些改动及连续两轮无新增问题的复审，再推送源码和新的签名标签。工作流的 Windows 原生测试、Linux race 和四目标构建通过后发布；下载核验全部九个附件及压缩包内容，再单独提交并推送 `version.json`，将 latest、prompt、force 都设为 `2.0.1`，下载页指向该 Release。

本次只改变本地客户端的 Mod 管理记录和发布产物命名，不删除玩家配置或旧远端 Release；`version.json` 在产物验收完成前保持原值。

## 2.0.1 发布验收（2026-12-03）

- [v2.0.1 Release](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/tag/v2.0.1) 已公开。签名标签指向 `5cf300fa777de308cc15d07255ee02ecd5088275`，不移动既有 v2.0.0。
- [源码 CI](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47068593583) 与 [Release 工作流](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47069552854) 均成功，包含原生 Windows 测试、Linux race、vet、发布保护和四目标构建。
- 经代理下载九个版本化附件，逐一匹配 GitHub API digest；八个产物同时匹配版本化 SHA256SUMS，四个压缩包内只有对应的同名程序，且与独立附件字节一致。Linux amd64 实际运行输出 `yagp v2.0.1 (commit: 5cf300f, built: 2026-12-03_16:47:38_CST)`。
- 产物验收后单独更新 `version.json`：latest、prompt、force 均为 `2.0.1`，下载页指向 v2.0.1。旧版取得新策略后强制提示升级；客户端仍由用户下载替换，不自动安装自身。
- 更新日志直接汇总 1.0 → 2.0.1 的用户可见变化；开发中缺陷及复审证据只记于 [REVIEW_2.0.md](REVIEW_2.0.md)。用户已确认预览包跑通；按要求未重复 Patch 全仓下载和整包同步。ARM64 实机、UNC 共享等未验证边界见复审记录。
