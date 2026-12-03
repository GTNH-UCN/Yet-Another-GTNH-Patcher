# YAGP 2.0 只读评审交接

本文件保留 2026-12-03 的评审基线，并在文末记录两路评审复核后的修补与验证。用户批准的 review-fix-commit 循环已达到连续两轮无新增可操作问题，修补已本地提交；该阶段未发布。后续 v2.0.1 授权与追加复审见文末，本地修补不属于已公开的 v2.0.0。

最新交付：v2.0.1 已按用户后续授权发布并完成九附件验收；本次策略提交将三档版本统一设为 2.0.1。下文“暂停”“未发布”等表述保留对应阶段的历史状态，当前发布证据见文末及 [发布指南](RELEASING.md)。

## 仓库与评审基线

| 项目 | 本机工作区 | 代码或资源基线 |
| --- | --- | --- |
| YAGP | `/home/deckadmin/dev/gtnh-sync` | `1228dbeeaeb205b62071505aaa4d87efe7523ab2` → `9365e2348572c311816440ae6cf42f90833a01fb`；签名标签 `v2.0.0` 指向后者 |
| Patch | `/home/deckadmin/dev/gtnh2026-patch` | `ac6ff65cbe6d3936950d35f995e0326ca1d9f751` → `1c07007e9d23b393b4a192a0f1a0ee14618e06fc`，包括完整包迁移与后续 Mod 调整 |

最初工作区另有未提交文档，评审后的本地提交包含源码、测试与文档修补，后续评审须同时查看新增提交以及 `git diff` 和未跟踪文件；本文件已纳入首次修补提交。开始前重新核对状态与 HEAD；若已出现后续提交，记录新的评审范围，不假定上述区间覆盖后来变化。

```bash
git -C /home/deckadmin/dev/gtnh-sync status --short --branch
git -C /home/deckadmin/dev/gtnh-sync diff 1228dbeeaeb205b62071505aaa4d87efe7523ab2..9365e2348572c311816440ae6cf42f90833a01fb
git -C /home/deckadmin/dev/gtnh-sync diff
git -C /home/deckadmin/dev/gtnh2026-patch status --short --branch
git -C /home/deckadmin/dev/gtnh2026-patch diff --stat ac6ff65cbe6d3936950d35f995e0326ca1d9f751..1c07007e9d23b393b4a192a0f1a0ee14618e06fc
git -C /home/deckadmin/dev/gtnh2026-patch diff
```

只读评审不修改代码、资源、清单或 Git 索引，不提交、推送、移动标签、重跑发布或调整升级策略。运行验证时使用隔离的临时实例和缓存，不对真实游戏目录执行同步或删除。

## 建议的两路分工

| 评审线 | 重点与入口 | 需要交付的结论 |
| --- | --- | --- |
| A：同步与文件安全 | `internal/patcher`，并追踪 `gamedir`、`netclient` 的相关边界；检查清单解析、固定提交、递归路径、忽略、备份、链接、取消和失败状态 | 有实际触发条件的缺陷，文件及行号，受影响路径，最小复现或测试证据 |
| B：交互与分发契约 | `internal/tui`、配置/版本调用方，以及 Patch 的生成器、工作流、真实清单与文档；检查确认选择、汉化衔接、发布兼容和目录还原 | 用户操作到实际文件行为是否一致，客户端与生成器是否遵守同一协议，文档是否夸大保障 |

两路均应核对另一端接口，避免只看单个函数；相同发现合并报告。区分代码证据、测试结果和未验证的推测，不以测试通过替代调用链审查。代理由用户另行安排，本文件本身不启动委派。

## 应满足的行为

- Patch 仅接受 main 固定提交的 schema 2 完整清单；文件从同一提交下载，不回退到旧 Release、整包或分支树。文件路径、摘要、显式大小和空目录均受验证。
- 原包、附属 Mod 和子目录资源采用相同规则。删除候选是 `mods/` 中未被目标清单及本地忽略列表保留的文件；配置目录的额外文件不被清理。
- 每项默认删除，焦点默认继续；文件行上的 Enter 只切换选项，继续按钮上的 Enter 才执行。取消不保存选择，确认只覆盖当次精确候选。
- `.yagcignore` 是本地精确路径列表，不接受通配符；不能阻止目标文件校验或安装。保留旧版本仍可能造成重复 Mod，客户端不进行 Mod ID 或依赖兼容性推断。
- 全部下载校验、备份和身份复核完成后才修改目标。安装、删除及状态写入失败可能留下部分结果，必须准确报告并保留恢复资料，不承诺自动回滚。
- 安全的实例内部链接继续支持；检查循环、别名、完整链接链的删除顺序、保留文件依赖、备份及管理文件的重定向。自身安装引起的别名变化不能掩盖外部修改。
- 一键更新先确认 Patch，再运行汉化，并在原固定清单下受控刷新目标身份；删除候选和忽略规则不能因此扩大或失去身份检查。
- 扫描、哈希、下载、应用和最终验证应处理取消；注意单文件替换、日志保存和成功状态保存之间的实际顺序。状态文件不是实例锁，不能保证多进程同时更新安全。

当前 Patch 清单为 299 项：275 个 Mod 目录文件、24 个配置文件，另声明空目录 `mods/1.7.10`。已移除 flamechunk，只发布 `vendingmachine-0.4.104__yagp__.jar`，旧 0.4.105 不在仓库及清单内。玩家若忽略本地旧版，仍可能自行保留它。

## 已有验证与限制

- YAGP 的 `go test ./...`、`go vet ./...` 和 Windows/Linux × amd64/arm64 本地构建通过。[CI](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47027290168) 包含 Windows 原生测试和 Linux 竞态检查，结果成功。本机未安装 C 编译器，不能将本机普通测试当作本机 race 结果。
- 删除选择页在 80×24、100×30 的实际 Model.View 渲染中检查过长英文/中文路径、按钮及键提示，并验证文件行 Enter 不提交。尚未验证四种平台上的全部真实终端、字体和游戏交互。
- 完整包初始快照 `fdf939f` 的 300 项资源在临时实例中通过完整同步、hash、空目录、替换/删除备份、忽略和第二次零下载验证；正式 GitHub 下载又补齐 10 个嵌套或含 `+` 文件名资源，核对了完整目标集合。这些实际资源验证使用临时测试覆盖文件，不属于仓库长期保留的 CI 测试。
- 后续 `1c07007` 调整通过本地 299 项完整清单检查、远端树/清单核对、新 JAR 下载 SHA-256 校验及 [Patch CI](https://github.com/GTNH-UCN/GTNH2026-Patch/actions/runs/47035209958)。此次资源调整没有重新做整包空实例下载，也没有启动 Minecraft 验证 Mod 运行兼容性。
- 原基线 Patch 生成器的 11 项测试涵盖递归资源、空目录在新检出中的保留、非法路径、链接、冲突及清单差异。资源清单通过 CI 不代表 Mod 之间必然兼容。

可在对应仓库中选择与发现相关的验证；没有新变化或疑点时不必重复全部检查：

```bash
# YAGP，Go 版本以 go.mod 为准；测试使用临时目录及本地 HTTP 服务。
go test ./...
go vet ./...
go test -race ./...  # 需要 CGO 和可用 C 编译器

# Patch，Python 3.12+；--check 不生成或修改清单。
PYTHONDONTWRITEBYTECODE=1 python3 scripts/test_build_manifest.py
PYTHONDONTWRITEBYTECODE=1 python3 scripts/build_manifest.py --check
```

## 发布交接与仍暂停的步骤

v2.0.0 的 [Release 工作流](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47033732294) 已成功，公开 Release 有九个附件；复核已完成全部九个附件的下载摘要验证：SHA256SUMS.txt 匹配 API digest，八个产物均匹配清单和 API digest，四个压缩包内二进制与独立附件一致。四平台公开二进制的实机运行和游戏验收仍未完成。Patch main 两次发布均已核对远端，旧 Patch Release `build-3-1` 保留不变。

客户端 `version.json` 的三档版本仍均为 1.0.0。强制升级步骤已由用户暂停；后续只读 review 不应修改该文件或把暂停解释为可自动恢复。完成评审并另行恢复发布流程后，再处理产物验收和策略更新。

评审报告应包含已覆盖范围、按严重度排序的可操作发现、明确未验证项，以及是否仍有发布阻塞；没有发现时也说明证据及范围限制。


## 评审后修补记录（2026-12-03，未发布）

结论：已按批准计划修补下列真实缺陷，本地全套测试、静态检查和四目标构建通过。**不恢复发布或强制升级**；Windows 原生新增用例、竞态检测和真实发布流程仍需在具备条件且获准的环境验证。既有 v2.0.0 标签及 version.json 未变；后续应以新版本交付修补。用户随后要求修补完成后本地提交，并持续复审至连续两轮无新问题；本轮记录作为首次修补的验证依据。

### 复核处置与回归证据

编号对应另一路评审报告，文件位置使用函数名，避免后续增行导致行号失效。

| 报告项 | 二次核实与最小修补 | 长期回归证据 |
| --- | --- | --- |
| 1：绝对目录链接/Junction | `inventory.go:identify` 在 Lstat/Readlink 前规范化父目录，仍通过 os.Root 访问 | `TestAbsoluteDirectoryLinksAndJunctions`；本地绝对链接通过，Junction 分支待 Windows 执行 |
| 2：API 限流 | `modpatch.go:resolveMainRevision` 对 403/429 读取 Git main 精确引用，共用 HTTP 客户端；“直连 API”不等于绕过代理，原代码也使用代理客户端 | `modpatch_network_test.go` 覆盖不同 HEAD、限流、固定 SHA URL、错误公告、取消及非限流不回退 |
| 3：状态误报 | `CheckModPatch` 区分传输与清单错误；`view.go:formatModPatchStatus` 显示实际原因 | `TestPatchStatusUsesRealCheckFailures` 走真实检查失败返回值 |
| 4：反向文件别名 | `prepared.go:acceptInstalledAliases` 与安装后的真实目标比较身份，避免把普通文件与 symlink inode 比较 | `TestInverseInstalledAliasUpdatesWithoutFalseTamper`，验证内容、备份及链接保留 |
| 5a：大小写别名误删 | `filesystem.go:checkRemovalDependency` 核对真实目录项，发现同项不同拼写先报错；不把两个大小写不同的硬链接混为一项 | `TestCaseDistinctHardlinksRemainSeparateEntries` 本地通过；`TestCaseAliasDependencyUsesActualDirectoryEntry` 在敏感卷跳过，待不敏感卷运行 |
| 5b：忽略项大小写身份漏检 | `inventory.go:lookupInventory` 精确查找优先，再按平台路径键匹配；`prepared.go:recheck` 使用相同规则 | `TestIgnoredCaseVariantStillDetectsChanges`，仅 Windows 运行，本地跳过 |
| 5c：父目录冲突与忽略拼写 | `manifest.go:validateArchivePaths` 登记隐式父目录；`scanMods` 不允许不同实体的 `.YAGCIGNORE` 静默失效 | `TestManifestAndArchiveRejectParentCaseConflicts`、`TestManagementIgnoreSpellingNeverSilentlyDisablesRules` |
| 6：删除依赖链 | `filesystem.go:linkTargetEntry` 保留 readlink 原文，先 EvalSymlinks 父路径再计算实例相对路径；依赖检查与排序共用 | `TestLinkParentDotDotCannotBreakRetainedFile`、`TestDeletionOrderingPreservesPhysicalParentSemantics` |
| 7：默认继续翻页 | `update.go:pageRemoval` 从当前视口翻页，按实际行高计算；没有改变默认继续和 Enter 语义 | `TestRemovalPagesFromContinueFollowVisiblePage`，覆盖 80×24、96×28、100×30、160×45 |
| 8：汉化覆盖管理数据 | `archive.go` 在包装剥离、目标预检及应用时检查管理路径与解析目标 | `TestTranslationCannotOverwriteManagementData`，直接/链接访问均在写入前失败 |
| 9 的父路径占用 | `gamedir/path.go:ResolveTarget` 要求现存祖先为目录，提前拒绝文件占父目录 | `path_test.go` 覆盖 followFinal 两种方式；Windows 原生待运行 |
| 10：重复哈希与取消误报 | 同次 scanMods 摘要在准备、重检及最终校验中复用，不跨阶段缓存；本地检查返回错误；TUI 汉化/Patch 分别拥有超时 | `TestLocalCleanDistinguishesDifferencesAndErrors`、`TestCheckModPatchDoesNotSwallowLocalCancellation`，另有既有身份变更及取消测试 |
| 11 的小文件双请求 | `netclient.DownloadURL` 接收清单已知大小，小于分片阈值直接完整 GET；下载校验响应取消 | `known_size_test.go` 覆盖零/小/大文件、取消哈希及取消后不替换目标 |
| 12：SHA 截断 | `view.go` 先显示双方 12 位 SHA，完整 SHA 写会话日志 | `TestPatchRevisionsRemainVisibleInExistingCards`，80×24 至 200×50；保留卡片样式 |
| 13：doctor 归因与覆盖 | `cmd/yagp:writeDoctorReport` 本地状态与远端检查分离，增加 Patch 清单诊断，各网络检查独立超时 | `cmd/yagp/main_test.go` |
| 14 的可达交互问题 | 调整目录页代理提示、恢复输入焦点、确认目录后的返回页及 Windows 候选去重 | `review_regressions_test.go` 的强制升级、代理提示和候选测试；未重做页面 |
| 15：发布覆盖和倒退 | `release.yml` 固定 tag SHA，同标签串行，两次检查公开状态；先 draft 附件后公开，再按最新 main 校验策略；新增 `cmd/release-policy` 只输出候选 | helper Go 测试与 `scripts/test_check_release.py` 五项；真实 Actions 尚未执行 |
| 16 的误删配置/只读链接/只读状态 | `removalTarget` 检查真正 unlink 的目录项，拒绝清理其他资源根；最终文件链接不检查目标写权限；汉化提前检查状态可写 | `TestDirectoryAliasCannotCleanOtherPayloadRoots`、`TestRemoveFileLinkKeepsReadonlyConfigTarget`、`TestTranslationReadonlyStateFailsBeforeDownload` |
| 独立复核：资源字节与 size | Patch `.gitattributes` 对 mods/config 关闭换行转换；生成器拒绝 bool、float、缺失/null、负数和溢出 size | Patch 生成器新增两项，包含临时 Git 仓库 autocrlf 的 LF/CRLF/二进制保真验证 |

### 不采纳或明确边界

- 报告 4 的“忽略文件不应被目标链接覆盖”：忽略仅免除额外文件删除，不免除清单目标安装。保留安全内部文件链接和备份行为，只修身份误判，不扩大忽略权限。
- 报告 9 的“先删除占位文件以完成文件转目录升级”及“自动清理断链”：会改变已批准的先校验/安装后删除策略，未实施。现在提前报错并提示用户自行调整，避免用清理扩大安装权限。
- 报告 11 的超大 Content-Range 导致 buildChunks OOM：未证实为正常同步的可达故障；现有路径在分片构造前创建并 Truncate 目标文件。未引入任意单文件大小上限或宣称该算术边界已经修复。
- 报告 14 的日志返回兜底、放大窗口后的滚动：没有复现为可达功能故障，不增加推测性状态分支。
- 报告 16 的通用 `backups/` 黑名单：没有本客户端实际受影响路径证据，可能影响合法共享资源目录，不扩大保留名范围。YAGP 自身 `.yagp-backups` 仍严格保护。
- `original_mode` 记录原目录项 Lstat 模式，链接条目不是其目标模式。补充手动恢复说明，不把现有日志解释为自动权限恢复协议。
- 首轮曾保留 `ManagedMods`；用户随后明确要求移除 1.0 Mod 管理兼容机制，后续 2.0.1 改动已移除该字段及统计写入链，见文末追加需求记录。
- 未实现 fsync 崩溃持久化、全实例事务、自动回滚或多进程锁；文档明确断电后必须核对实际数据。

### 本轮实际验证及尚未验证项

- 工具：本机 Go 1.27.4，`GOCACHE=/tmp/yagp-go-cache`、`GOPROXY=off`、`GOTOOLCHAIN=local`。`go test ./...`、`go vet ./...` 全部通过。测试使用临时实例和本地 HTTP 服务，不操作真实玩家目录。
- Windows/Linux × amd64/arm64 四个目标交叉构建通过，输出到 `/tmp/yagp-review-build.lCjesH/`。本机 Linux amd64 的 `--version` 正常输出 `v2.0.0 (commit: dev, built: local)`，这是未注入发布元数据的工作区构建，不是新发布或公开附件运行验收。
- 发布保护 Python 5 项、Patch Python 13 项通过；`build_manifest.py --check` 验证 299 文件及 1 空目录。两仓资源/manifest 无差异；两仓 `git diff --check`、Go 格式检查及 workflow YAML/Bash 语法检查通过。
- TUI 测试直接调用 Model.Update/View，验证翻页、焦点、SHA、卡片和终端宽高边界；本轮未改 styles.go，未做 Windows Terminal 字体及真实终端人工视觉验收。
- 本机无 gcc/clang，未跑本轮 race；旧基线 CI 成功不能代表本轮竞态验证。新增 Windows Junction、忽略大小写和父路径用例尚未在 Windows 原生执行；Linux 大小写不敏感卷尚未实测；Windows 8.3 短路径也未实测。
- 公开九附件的字节校验已完成；四平台公开二进制运行、新版 299 项整包空实例网络同步和 Minecraft Mod 兼容性仍未验收，旧的 300 项临时实例证据不能替代这些项目。
- 新发布工作流仅做本地语法与门禁测试，未触发 GitHub Actions、上传、公开、打标签、推送或升级策略修改。上述未验证项保持显式记录，不能把本轮修补解释为发布放行。


## 提交后的复审循环

原始需求保持：专用客户端按固定 main 完整清单同步原包及附属 Mod，校验大小与 SHA-256，还原子目录及空目录；清单外 Mod 逐项默认删除、允许忽略并保存在本地，默认焦点继续。现有 TUI 卡片、配色及页面结构保留。发布、强制升级与覆盖既有标签不属于此次授权。

### 第 1 轮：发现并修复 2 项（不计入连续无问题轮次）

基线为客户端 `d2da30a`、Patch `aa716ee`。两路只读复审分别检查文件安全，以及网络、交互、CLI、发布与生成器；主代理交叉复核调用链与原始需求。

- `prepared.go:checkDependencies` 将所有历史忽略路径加入依赖检查：当 `optional/old.jar` 已不存在、`mods/optional` 变为普通额外文件时，ENOTDIR 误阻止已确认删除。修补先做只读存在性检查，仅跳过 ENOENT/ENOTDIR，其他错误仍向上传递；真实存在路径继续接受边界与别名检查。长期用例 `TestStaleIgnoreDoesNotBlockConfirmedRemoval` 覆盖父目录变文件和父目录不存在两种情况，并核验备份和忽略列表未丢失。
- `ApplyPreparedModPatch` 的空目录循环未响应取消。临时复现中首目录建立后取消，仍创建了全部 2000 项；修补在每次目录操作前检查上下文，长期用例 `TestCancellationStopsRemainingEmptyDirectories` 使用确定性取消验证后续目录与成功状态均未创建。

交互/分发线未发现新代码问题，独立复跑定向 Go 测试、发布保护 5 项、Patch 13 项及 299 项清单通过。同步修正交接文件已跟踪的表述；无界面、资源、清单、版本策略或发布行为调整。修补后重新运行全套 Go 测试、vet 及四目标构建；后续从此修补提交重新累计连续无问题轮次。

### 第 2 轮：无新增可操作问题（连续 1/2）

客户端修补提交 `b154a5f`，Patch 仍为 `aa716ee`。重新安排两路独立只读复审，范围为客户端 `1228dbe..b154a5f`、Patch `ac6ff65..aa716ee`，不只检查最后的局部差异。

- 同步线核对完整清单、扫描/忽略、下载校验、备份、链接依赖、安装/删除、汉化刷新和状态保存，确认第 1 轮两项修补；patcher 全套及 gamedir 定向测试通过。
- 交互/分发线核对网络固定提交、TUI/CLI 生命周期、发布门禁与策略候选、生成器及资源字节；无缓存定向 Go 测试、发布保护 5 项、生成器 13 项及 299 文件/1 空目录清单检查通过。
- 主代理复核原始需求及累计差异，两仓工作区干净。未发现需要修补的新问题，未创建空修复提交。

### 第 3 轮：无新增可操作问题（连续 2/2，循环完成）

代码基线仍为客户端 `b154a5f`、Patch `aa716ee`。再次使用两路新的只读评审，分别侧重跨模块契约，以及网络、交互与分发。主代理核对累计差异和不变项。

- 已核对准备→确认→汉化→刷新→应用→清理→状态的完整链路，固定提交和生成器/客户端契约、目录还原、逐项删除/忽略与默认继续、失败及取消后恢复资料一致；没有引入自动回滚、额外清理或 UI 重设计。
- 网络限流备用查询不改变协议，下载校验与取消传播保持；发布固定标签、草稿附件、公开门禁与策略单调校验保持。未发现新的可操作缺陷。
- 本轮以完整调用链、测试实现和累计差异复核为主，复用未变化代码的已通过测试与四目标构建证据，没有重复全套测试。两仓差异检查通过，资源/manifest、样式、客户端版本和在线策略未改变。

用户要求的“连续两轮无发现”已完成，含义是上述范围内连续两轮未发现新的可操作问题，不是对所有运行环境的无缺陷保证。最终仅补充本复审记录的文档提交；未推送。Windows 原生、大小写不敏感卷、本机 race、真实终端、四平台公开二进制运行、299 项完整网络同步、Minecraft 兼容性及真实新发布流程的验证缺口仍保留，发布与强制升级不得据此自行恢复。


## 2.0.1 追加需求与发布前复审

用户已确认预览包跑通，并授权 v2.0.1 发布及强制升级。追加需求为：Release 九个附件以及包内程序统一携带版本号；本次更新日志直接汇总 1.0 → 2.0.1 的用户可见变化，不列开发过程中引入又修复的问题；移除 1.0 的受管 Mod 名单兼容残留。

旧后缀/接管名单代码此前已删除。本次进一步删除 `InstanceState.ManagedMods`、`SyncStats.ModFiles` 和所有收集、写入点。旧 JSON 中未使用的字段由普通解码规则忽略，汉化状态保留；没有添加新的兼容分支，清理范围只取完整清单与本地忽略项。`TestFullSnapshotDoesNotMaintainFormerManagedList` 验证普通文件和旧标记文件一视同仁，旧名单不影响清理，保存状态不再携带旧字段。

本次追加后重新进行 review-fix，连续两轮无新增可操作问题后才能进入已授权的发布步骤。此前两轮无问题仅作为旧基线证据，不替代这次复审。最终强制升级策略在产物验收后单独提交。

追加改动的发布前验证：全套 `go test ./...`、`go vet ./...`、Windows/Linux × amd64/arm64 构建通过；发布 Python 6 项通过（新增执行实际打包命令的版本化命名、上传集合、压缩内容和摘要验证），Release YAML/Bash 语法与差异检查通过。用户预览验收之外的 Windows 原生/race 将由发布工作流再次验证。

### 追加需求复审与 Windows 原生验证

- 附件命名、用户更新日志和旧受管名单移除已完成两轮独立只读复审，无新增可操作问题。随后将大小写依赖测试改用生产 `removalEntries` 返回的规范化路径键，再次完成两轮复审。
- 提交 `6e4b147` 的原生 Windows CI 揭示 Junction 未被 `filepath.EvalSymlinks` 展开，以及测试把 POSIX 的“目录链接/..”语义套用于 Windows。修正使用 Windows 只读元数据句柄取得最终路径；实例根、安装目标和删除依赖共用解析器，仍保留边界检查及 `os.Root` 访问约束。
- 初轮复核发现旧 Windows 的长路径输入需要扩展前缀；补齐 DOS/UNC 前缀和超过 260 字符的 Junction 用例后，两位评审者依次完成独立只读复审，连续两轮未发现新问题。非 Windows 保留原解析行为；Windows 断链在预检时拒绝，未跳过 Junction 测试。
- 最终源码提交 `5cf300fa777de308cc15d07255ee02ecd5088275` 的 [CI](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47068593583) 成功：Windows 原生测试、Linux race、vet、发布保护测试及四目标构建均通过。签名标签 `v2.0.1` 指向此提交，维护者签名已验证。
- 本次原生 CI 补齐 Windows Junction、大小写及只读路径的自动化验证，不等于所有 Windows 版本和存储环境实测。UNC 实际共享、Windows 8.3 短路径、Linux 大小写不敏感卷、ARM64 实机与 Windows Terminal 人工视觉检查仍未验证。用户已确认预览包跑通，并明确无需重复 Patch 全仓下载或整包同步；本次未进行这些耗时测试，也未操作真实玩家实例。

### v2.0.1 产物验收与强制升级交付

[Release 工作流](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/actions/runs/47069552854) 全部成功，[v2.0.1](https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/tag/v2.0.1) 已公开。经现有代理下载全部九个版本化附件，大小和 GitHub API SHA-256 摘要全部匹配；校验清单覆盖且只覆盖八个产物，四个压缩包内同名二进制与独立附件逐字节一致。Linux amd64 实际启动报告版本 `2.0.1`、提交 `5cf300f`。下载实测约 2.82–7.04 MiB/s（不计小型校验清单）。本机验收报告保存在 `/tmp/yagp201-verified-9hzq_cuz/verification.json`，该临时路径不作为长期依赖。

随后用 `cmd/release-policy` 根据现有策略生成并校验强制升级配置，三档版本统一为 `2.0.1`，下载页指向已验收 Release，更新说明仅包含 CHANGELOG 的七条用户变化。以维护者身份单独提交策略和本次记录，不重发或移动已公开版本。Patch 仓库保持 `aa716ee`，资源及 manifest 与 Mod 调整提交 `1c07007` 一致。
