# 客户端发布指南

客户端仓库为 `GTNH-UCN/Yet-Another-GTNH-Patcher`。补丁资源及 main 清单校验由独立的 `GTNH-UCN/GTNH2026-Patch` 仓库维护，两者不共用版本号或发布标签。

## 发布前准备

1. 确认目标工作区的 `git status --short --branch`、远端状态和完整差异，保留无关工作；不得覆盖现有标签。
2. 更新 `internal/version/version.go` 中的默认 `Version`，并在 `CHANGELOG.md` 为新版本增加 `## [版本号] - YYYY-MM-DD` 节。至少包含一条变更列表；Release 工作流会提取这一节作为发布说明，缺失时停止发布。
3. 准备 `version.json` 的最新版本及升级策略，在 Release 附件发布并验证可下载后再推送，保持 `force_version <= prompt_version <= latest_version`。只将不再兼容的旧客户端纳入强制升级，普通功能升级使用推荐或可选升级。
4. 核对 README、[使用指南](USAGE.md)、[架构](ARCHITECTURE.md) 和[协议](PATCH_SPEC.md)，特别是下载文件名、状态位置与失败保护范围。

1.0.0 的发布策略为：`latest_version=1.0.0`、`prompt_version=1.0.0`、`force_version=1.0.0`。低于 1.0.0 的用户需要先升级；1.0.0 用户无需升级。客户端只检查版本并打开下载页，不自动替换自身。

## 验证与提交

Go 版本以 `go.mod` 为准。普通构建不需要 CGO；`-race` 需要支持的宿主平台及 C 编译器。

```bash
gofmt -l .
go vet ./...
go test -race ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o bin/yagp-windows-amd64.exe ./cmd/yagp
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -o bin/yagp-windows-arm64.exe ./cmd/yagp
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/yagp-linux-amd64 ./cmd/yagp
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o bin/yagp-linux-arm64 ./cmd/yagp
git diff --check
```

上述环境变量写法适用于 Bash；PowerShell 使用 `$env:GOOS`、`$env:GOARCH`、`$env:CGO_ENABLED`。本机缺少 C 编译器时可先运行 `go test ./...`，并明确记录竞态检测缺口；GitHub 的 CI 和 Release 工作流仍会执行 `-race`。

通过检查后，使用维护者身份提交。发布应指向已提交且工作区干净的目标，不将临时下载或构建缓存提交到仓库。

## 标签发布

下列命令用于已经审阅并获准发布的目标提交，以 1.0.0 为例；版本升级时替换为对应标签，不重复运行已有版本。

```bash
git push origin main
git tag -a v1.0.0 -m "YAGP v1.0.0"
git push origin refs/tags/v1.0.0
```

`v*` 标签触发 `Release` 工作流：静态检查与竞态测试 → 提取版本 Changelog → 注入版本、提交号和构建时间 → 构建四平台文件 → 生成压缩包与 `SHA256SUMS.txt` → 发布 GitHub Release；手动指定升级策略时，只有产物发布成功才更新 main 的版本策略与对应 Changelog，并在推送前运行版本校验。任一步失败应先调查日志，不移动已公开标签或覆盖产物来隐藏失败。

仅推送 `main` 会触发 CI，不发布客户端。需要使用手动工作流时，在 GitHub Actions 的 `Release` 中填写同一版本标签；`version_policy=keep` 不修改 `version.json`，`optional/prompt/force` 在 Release 发布成功后按策略更新版本和当前更新日志，通过版本校验后再提交并推送到 `main`。发布失败不会提前公布强制升级门槛。手动执行构建的是所选工作流引用的提交，必须核实它与目标标签一致。

## 发布验收

- 标签指向预期提交，Release 的版本号与 Changelog 一致，工作流成功，发布为正式版本。
- 共九个附件：Windows/Linux × amd64/arm64 的四个可执行文件、四个压缩包，以及 `SHA256SUMS.txt`。GitHub 自动提供的 Source code 下载不计入附件。
- 从 Release 下载对应可执行文件和校验清单，核对 SHA-256。Linux 可使用 `sha256sum`，PowerShell 可使用 `Get-FileHash -Algorithm SHA256`。
- 在匹配的系统上运行 `--version`，核对版本号、目标提交及构建时间；交叉构建不代替 Windows 或 ARM64 实机体验验证。
- 查询公开 `version.json`，核对三档策略和下载页面；旧版升级提示应指向可下载的新 Release。

更新客户端只替换可执行文件；不删除用户配置、`.yagp-state.json` 或游戏资源。Patch 失败可按实例 `.yagp-backups/` 的记录手动恢复相关文件；汉化及整个实例恢复仍需要玩家自己的备份，客户端 Release 不包含游戏文件备份。

CI 与 Release 均运行 Windows 原生测试，覆盖链接、只读文件与大小写行为；Linux 执行竞态测试。CI 与 Release 都构建 Windows/Linux × amd64/arm64 四个目标。

## 2.0 协议切换

先联合验证客户端与完整 Patch 清单，随后推送 Patch main（包括由自动 Release 改为仅校验的工作流），保留现有旧 Release。再推送客户端 main 和 v2.0.0 标签，等待四平台产物、Windows 原生测试及 Linux 检查完成。验证发布下载和新版 Patch 同步后，使用维护者身份单独提交 version.json 的强制升级策略。不得在可下载产物就绪前提高最低版本。

Patch 的清单生成、空目录声明和验证命令以独立仓库 README 为准。只发布 main 的清单与资源，不再上传逐文件 Release 附件。
