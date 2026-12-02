# 在线版本控制与远端补丁仓库规范 (Patch & Version Spec)

本文档定义 `Yet-Another-GTNH-Patcher` (`yagp`) 的两套核心远端协议：
1. 客户端自身的启动更新控制文件 `version.json`；
2. 远端 Mod / Config 补丁仓库的 `__yagp__` 增量同步规范。

---

## 一、客户端在线版本控制 (`version.json`)

客户端启动时会自动读取本仓库 `main` 分支根目录下的 `version.json`（优先通过免配额 Raw 通道拉取，自动回退 REST API）。

此功能负责检测升级和打开下载页面。用户下载新版可执行文件后手动替换旧程序，偏好配置及实例状态保留。发布步骤见[发布指南](RELEASING.md)。

### 1. 字段定义

```json
{
  "latest_version": "0.3.0",
  "prompt_version": "0.2.0",
  "force_version": "0.1.0",
  "release_url": "https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/latest",
  "changelog": [
    "新增某某补丁特性",
    "修复某某边缘场景问题"
  ]
}
```

### 2. 版本单调性与三级触发逻辑

必须满足语义化版本单调约束：`force_version <= prompt_version <= latest_version`（CI 单元测试会自动校验该约束，防止误配）。

假设客户端当前自身版本为 `current`：

| 条件判定 | 触发等级 | 客户端行为 |
| :--- | :--- | :--- |
| `current < force_version` | **强制升级 (`UpdateForce`)** | 启动后直接进入红色**强制升级拦截界面**，展示更新日志与下载页按钮，禁止继续执行打补丁操作（用于补丁协议发生不兼容变更时保护整合包） |
| `force_version <= current < prompt_version` | **弹窗提示升级 (`UpdatePrompt`)** | 启动后弹出升级推荐卡片，用户可按 `o` 打开下载页，或按 `Enter` / `Esc` 关闭提示继续使用 |
| `prompt_version <= current < latest_version` | **温和可选更新 (`UpdateOptional`)** | 不打断操作，仅在顶栏显示黄色胶囊徽章 `↑ 新版 vX.Y.Z`（按 `u` 可随时查看更新说明） |
| `current >= latest_version` | **已是最新 (`UpdateNone`)** | 正常进入主界面 |

> **常用配置技巧**：若希望所有旧版用户在启动时都收到弹窗提醒（但不强制锁死），只需将 `prompt_version` 设为与 `latest_version` 相同即可。

---

## 二、Mod / Config 补丁仓库规范 (`__yagp__` 增量同步)

### 1. `__yagp__` 模组命名空间约定

为确保补丁工具只管理补丁包引入的额外/魔改模组，**远端补丁仓库放入 `mods/` 目录下的所有受管模组文件必须在 `.jar` 扩展名前添加 `__yagp__` 后缀**，例如：

- `mods/CustomFix-1.0.2__yagp__.jar`
- `mods/SearchHelper-2.1.0__yagp__.jar`

同步行为契约（**基于文件名与哈希，远程优先**）：
1. **新增**：远端存在 `mods/A__yagp__.jar`，本地不存在 → 多线程下载写入本地。
2. **冲突/更新**：本地已存在同名文件（含 `mods/*__yagp__.jar` 或 `config/...`），但本地文件 SHA-256 与远端不一致 → **无条件以远端版本覆盖本地**。
3. **未变跳过**：本地同名且哈希完全一致 → 直接跳过网络拉取与磁盘覆写。
4. **过期清理**：本地 `mods/` 下存在以 `__yagp__.jar` 结尾的文件（例如旧版 `CustomFix-1.0.1__yagp__.jar`），但该文件名已不在远端最新补丁列表中 → 同步成功后**自动删除该旧文件**，杜绝 Forge 重复 Mod 崩溃。
5. **前缀迁移**：本地旧版 `mods/__yagp__*.jar` 已属于 YAGP 管理；后缀补丁成功同步后自动清理旧前缀文件。分支/清单模式在下载、校验失败或安装前取消时保留原文件。
6. **安全边界**：自动清理仅涉及后缀受管文件和旧前缀 `.jar` 文件；其他 Mod 保留。下述固定名单中的手动安装附属 Mod 只有经过本次接管确认和成功同步才删除。

### 旧版附属 Mod 接管

执行补丁同步或一键更新前，仅检查 `mods/` 直属普通文件，精确匹配以下 24 个完整文件名（不匹配其他版本、子目录或符号链接）：

```text
TwistSpaceTechnology-0.8.5.jar
ysmu-3.1.jar
pico8-0.4.1.jar
gtnhplanner-0.2.0-beta.3.jar
flamechunk-1.0.1.jar
neb-1.0.4-1.7.10.jar
ae2thing-1.4.3.jar
programmablehatches-0.2.1p11.jar
spark-1.10.19-forge1710.jar
minopp-1.2.3.jar
functionalstorage-1.2.5.jar
worldedit-1.0.2.jar
neiguess-1.2.2.jar
EZMiner-6.6.jar
ae2_auto_pattern_upload-1.1.3-gtnh2.9.0.jar
appliedcooking-1.9-gtnh.jar
OmniOcularUnofficial-v1.7.2.jar
bqext-0.2.5.jar
G-Ray-0.1.0.jar
World-Tooltips-1.7.10-1.2.3-79.jar
trashslot-mc1.7.10-1.0.31.jar
vmtweak-v0.0.5-GTNH290-rc2.jar
msbf-v1.0.jar
jmsync-build-5-main.1+32e22c89d4.jar
```

界面显示“检测到存在手动安装的附属Mod，将会删除Mod并由YAGP进行管理，是否继续？”及实际命中的文件名，默认选中取消。取消会停止本次更新；单独更新汉化不触发接管。

确认仅对本次任务和展示过的文件名有效。按明确的 Mod 名称前缀匹配唯一受管替代包，允许远端升级版本，例如 `ysmu-3.1.jar` 可迁移到 `ysmu-3.2__yagp__.jar`。缺少替代包或同一 Mod 有多个候选版本时停止接管。分支/清单模式在下载前验证替代关系，再暂存并校验全部下载；下载失败或哈希不符不替换原文件。同步成功且本地替代包解析为实例内的普通文件后，才删除已确认的旧文件。允许安全的实例内文件链接；如果保留文件的链接链依赖本次待删除的手动或受管 Mod，则在写入前拒绝执行，避免清理后留下断链。安装或删除阶段发生错误可能留下部分已完成操作，界面会报告失败；此流程不提供整个实例的事务回滚。

### 2. 支持的三种远端仓库发布形态（自动识别）

默认仓库为 [GTNH-UCN/GTNH2026-Patch](https://github.com/GTNH-UCN/GTNH2026-Patch)。客户端 `internal/patcher` 按以下优先级自动探测分发形态：

#### 形态 A（最推荐）：GitHub Release 发布 `manifest.json` + 单文件附件
适合大体积 Mod 频繁小幅更新。清单是当前版本受管 Mod、配置与允许资源目录的**完整快照**，不能只列本次变化的文件；客户端读取清单后，仅下载缺失或哈希不一致的文件：

```json
{
  "version": "build-3-1",
  "files": [
    {
      "path": "mods/ExampleMod-1.2.0__yagp__.jar",
      "sha256": "e55cffc81a5ad8cfe85239d944a3ae9513645a9eed79bc884f51b80b2760fc46",
      "size": 3,
      "url": "https://github.com/GTNH-UCN/GTNH2026-Patch/releases/download/build-3-1/file-2d8de03f47f66cd55aef71943c75825e2aeaae44abda245d0442cd79e74e9720.bin"
    },
    {
      "path": "config/example.cfg",
      "sha256": "8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4",
      "size": 2,
      "url": "https://github.com/GTNH-UCN/GTNH2026-Patch/releases/download/build-3-1/file-f35107cc465aea59d2848d73be33a9e67dee90b09d280d860edad589acdc1314.bin"
    }
  ]
}
```

上例摘要对应 `mod` 和 `hi`，仅用于说明协议；真实 Mod 附件使用原始 jar 内容。补丁仓库的 `scripts/build_release.py` 从源文件计算实际字段，不手工维护摘要。

字段与校验要求：

- `version` 使用不可变 Release tag，如 `build-<run_number>-<run_attempt>`；客户端兼容旧清单缺少版本时使用 Release tag。
- `files` 必须非空；允许受管 Mod 集合为空，但此时本地全部受管 Mod 的清理必须经过独立确认。`path` 是相对 `.minecraft` 的规范 `/` 路径，仅允许直属 `mods/*__yagp__.jar`，以及递归的 `config/`、`scripts/`、`resources/`、`resourcepacks/`、`shaderpacks/` 文件；禁止越界、反斜杠、Windows 保留名称、尾随空格/句点、大小写冲突和文件/父目录冲突。
- 每个文件必须声明内容的 64 个十六进制字符 `sha256`、非负字节数 `size` 和绝对 HTTP(S) `url`。零字节只允许对应空内容摘要；非空文件不能省略大小。可选 `git_sha` 若存在也会校验。
- 附件名为 `file-<完整相对路径 UTF-8 的 SHA256>.bin`，与 `path` 一一对应；哈希的是路径，内容摘要单独存放在 `sha256`。附件名使用 ASCII，避免 `+`、中文和重复文件名的兼容问题。客户端仍按 `path` 安装为原始 jar/config 文件名。
- 清单大小上限为 4 MiB。优先使用附件公开下载地址，失败再尝试附件 API；GitHub 提供附件摘要时同时校验清单自身 SHA-256。

客户端检查本地文件哈希和大小，不仅比较版本号。同版本的缺失或损坏文件也会修复。全部变化文件暂存并校验通过后才开始安装、接管和过期 Mod 清理；下载失败或校验失败时保留原文件。安装/清理阶段的磁盘错误仍可能留下部分已完成操作，不提供全实例事务回滚。

发布流程：在固定提交上生成完整清单与全部附件，先创建 draft Release，上传所有单文件附件，最后上传 `manifest.json`，全部成功后才公开并标记 latest。使用独立 tag，不覆盖已公开版本；失败的 draft 不应作为最新补丁供客户端下载。

如果最新 Release 存在 `manifest.json` 但读取或校验失败，客户端显示“清单不可用”并停止，不切换到整包或分支。只有 Release 未提供清单时才考虑下面的兼容分发形态。

#### 形态 B：GitHub Release 发布 `.7z` 或 `.zip` 整包
与 `Translation-of-GTNH` 打包方式一致，将 `mods/*__yagp__.jar`、`config/...`、`shaderpacks/...` 打包为一个 `.7z` 或 `.zip` 发布到 Release。客户端多线程拉取压缩包后，会在解压时逐文件校验本地 SHA-256（仅改写变化文件），并自动清理包外残留的旧版 `mods/*__yagp__.jar` 及旧前缀 `mods/__yagp__*.jar` 文件。

#### 形态 C：直接推送到 GitHub 仓库默认分支（无需配置 Release）
直接将 `mods/*__yagp__.jar` 及六个允许目录内的配置、资源提交在公开仓库默认分支即可。客户端先解析 HEAD 的提交及根树，拒绝截断的文件树；按 Git Blob SHA-1 比对差异，通过固定提交的 Raw URL 多线程下载变动文件，并在安装前校验 Git Blob SHA-1，避免混用不同提交及逐分片消耗 API 配额。

## 三、当前源码的同步边界与兼容性

- 三种 Patch 分发模式的实际安装集合限于 `mods/config/scripts/resources/resourcepacks/shaderpacks`。`saves/journeymap/schematics` 不安装；显式清单越界时报错，分支/整包的非补丁资料跳过。汉化包保持其原有用途，不套用这六个资源目录。
- 完整快照必须有有效文件；零受管 Mod 是合法的“移除全部受管 Mod”状态。客户端先列出确切后缀受管及历史前缀名单，默认取消。确认不覆盖普通手动 Mod；名单变化时必须重新检查，不能扩大清理范围。
- Prepare 阶段固定快照、检查归档条目和替代关系、生成确认名单，不修改游戏文件。Apply 阶段重新检查实例与批准名单，再安装、清理和保存最新状态。一键更新先完成这些确认，再依次更新汉化和 Patch。
- 实例内链接允许，越界链接拒绝；Patch 也拒绝通过内部链接写入 `saves/journeymap/schematics`，其他实例内共享资源目录可正常使用。只读文件不自动解除属性。最终替换使用同目录临时文件，失败不会先删除原文件；仍不承诺全实例回滚。
- Release 查询错误不触发分支安装，只有确认没有发布资源或已取得的 Release 没有支持附件时才探测分支。只有预发布版本的仓库继续支持。
- 0.2.0 客户端会拒绝包含新增资源目录或零受管 Mod 的 Release 清单。维护者使用这些能力前须安排客户端兼容性升级；本次源码修改不会自动更新独立补丁仓库或线上升级门槛。
