# 在线版本控制与远端补丁仓库规范 (Patch & Version Spec)

本文档定义 `Yet-Another-GTNH-Patcher` (`yagp`) 的两套核心远端协议：
1. 客户端自身的启动更新控制文件 `version.json`；
2. 远端 Mod / Config 补丁仓库的 `__yagp__` 增量同步规范。

---

## 一、客户端在线版本控制 (`version.json`)

客户端启动时会自动读取本仓库 `main` 分支根目录下的 `version.json`（优先通过免配额 Raw 通道拉取，自动回退 REST API）。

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

确认仅对本次任务和展示过的文件名有效。按明确的 Mod 名称前缀匹配唯一受管替代包，允许远端升级版本，例如 `ysmu-3.1.jar` 可迁移到 `ysmu-3.2__yagp__.jar`。缺少替代包或同一 Mod 有多个候选版本时停止接管。分支/清单模式在下载前验证替代关系，再暂存并校验全部下载；下载失败或哈希不符不替换原文件。同步成功且本地替代包为普通文件后，才删除已确认的旧文件。安装或删除阶段发生错误可能留下部分已完成操作，界面会报告失败；此流程不提供整个实例的事务回滚。

### 2. 支持的三种远端仓库发布形态（自动识别）

默认仓库为 [GTNH-UCN/GTNH2026-Patch](https://github.com/GTNH-UCN/GTNH2026-Patch)。客户端 `internal/patcher` 按以下优先级自动探测分发形态：

#### 形态 A（最推荐）：GitHub Release 发布 `manifest.json` + 单文件附件
适合大体积 Mod 频繁小幅更新，客户端仅下载哈希有变化的单个文件，真正零多余流量：

```json
{
  "version": "2026.12.01-1",
  "files": [
    {
      "path": "mods/ExampleMod-1.2.0__yagp__.jar",
      "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
      "size": 458120,
      "url": "https://github.com/GTNH-UCN/Your-Patch-Repo/releases/download/v2026.12.01/mods_ExampleMod-1.2.0__yagp__.jar"
    },
    {
      "path": "config/example.cfg",
      "sha256": "8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4",
      "size": 1024,
      "url": "https://github.com/GTNH-UCN/Your-Patch-Repo/releases/download/v2026.12.01/config__example.cfg"
    }
  ]
}
```

#### 形态 B：GitHub Release 发布 `.7z` 或 `.zip` 整包
与 `Translation-of-GTNH` 打包方式一致，将 `mods/*__yagp__.jar`、`config/...`、`shaderpacks/...` 打包为一个 `.7z` 或 `.zip` 发布到 Release。客户端多线程拉取压缩包后，会在解压时逐文件校验本地 SHA-256（仅改写变化文件），并自动清理包外残留的旧版 `mods/*__yagp__.jar` 及旧前缀 `mods/__yagp__*.jar` 文件。

#### 形态 C：直接推送到 GitHub 仓库默认分支（无需配置 Release）
直接将 `mods/*__yagp__.jar` 与 `config/...` 提交在公开仓库默认分支即可。客户端先解析 HEAD 的提交及根树，拒绝截断的文件树；按 Git Blob SHA-1 比对差异，通过固定提交的 Raw URL 多线程下载变动文件，并在安装前校验 Git Blob SHA-1，避免混用不同提交及逐分片消耗 API 配额。
