# 在线版本控制与远端补丁仓库规范 (Patch & Version Spec)

本文档定义 `Yet-Another-GTNH-Patcher` (`yagp`) 的两套核心远端协议：
1. 客户端自身的启动更新控制文件 `version.json`；
2. 远端 Mod / Config 补丁仓库的第二版完整清单规范。

---

## 一、客户端在线版本控制 (`version.json`)

客户端启动时会自动读取本仓库 `main` 分支根目录下的 `version.json`（优先通过免配额 Raw 通道拉取，自动回退 REST API）。

此功能负责检测升级和打开下载页面。用户下载新版可执行文件后手动替换旧程序，偏好配置及实例状态保留。发布步骤见[发布指南](RELEASING.md)。

### 1. 字段定义

以下仅为三级策略示例，不代表当前线上值；实际值以仓库 `version.json` 为准。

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

## 二、第二版完整 Patch 清单

YAGP 2.0 仅从配置仓库的 `main` 获取 Patch。先解析完整提交 SHA，再读取该提交根目录 `manifest.json`，所有文件也从同一提交的 Raw 地址下载。清单不包含下载 URL 或自身提交号；运行状态使用完整提交 SHA 标识版本。

查询 main 的 REST 请求返回 403/429 时，允许通过同一 HTTP 客户端读取 Git smart HTTP 的 `refs/heads/main`。该备用查询渠道不改变清单协议或固定提交规则；其他 HTTP 错误、无效引用或清单错误停止检查。

```json
{"schema_version":2,"directories":["mods/1.7.10"],"files":[
{"path":"mods/Example-1.0.jar","sha256":"e55cffc81a5ad8cfe85239d944a3ae9513645a9eed79bc884f51b80b2760fc46","size":3}
]}
```

- `files` 是完整文件快照，不能只列变化项；至少包含一个 `mods/` 下的文件，不接受仅配置清单来清空全部 Mod。每个文件声明实例相对路径、64 位十六进制 SHA-256 和准确非负 int64 整数 `size`；`size` 不可省略、为 null、布尔值或小数。零字节文件必须匹配空内容摘要。清单不分析 JAR 的 Mod ID、版本或加载兼容性。
- `directories` 声明需要还原的空目录。普通父目录从文件路径自动创建；Git 不保存空目录，生成器必须保留已有的显式声明。
- 文件路径允许 `mods/config/scripts/resources/resourcepacks/shaderpacks`，支持递归子目录及非 JAR 资源；Mod 文件名无需后缀。禁止路径穿越、Windows 保留名称、大小写冲突（包括隐式父目录）、文件/目录冲突和本地管理路径。
- JSON 根对象及文件记录拒绝未知字段，包括旧协议的 `version`、`url`、`git_sha`；不支持或无效的清单停止同步，不回退旧 Release、归档或分支树扫描。清单中的资源必须与该提交的实际内容一致。

客户端协议允许上述六个资源目录；当前 GTNH2026-Patch 生成器只扫描 `mods/` 和 `config/`，该仓库的 `scripts/` 是维护工具，不能作为游戏脚本上传。目录应按所属仓库的生成器规则处理。

Patch 仓库的 `.gitattributes` 将 `mods/**`、`config/**` 设为 `-text`，保持 Git blob、工作区文件及 Raw 下载的原始字节一致，避免 `core.autocrlf` 改写文本资源后与清单摘要不符。

### 删除与忽略

递归比较本地 `mods/` 与清单。清单外文件（包括旧原包 Mod、附属 Mod、资源或缓存）进入逐项删除/忽略界面，默认删除、焦点默认继续。取消不保存选择；批准只覆盖当前精确名单，本地身份或内容变化会要求重新检查。

`mods/.yagcignore` 使用 UTF-8，每行一个相对 `mods/` 的精确文件路径，用 `/` 分隔子目录，不支持通配符。它由客户端本地维护，不纳入远端清单或删除名单。读取失败停止操作。删除对应记录可撤销忽略；目标清单中的文件始终按 hash 同步，忽略不能屏蔽它。

保留额外 Mod 可能导致同一 Mod 的两个版本同时加载，工具不推断兼容性。自动删除仅针对批准的文件，不递归删除整个目录，不清理配置目录中的额外文件。

### 应用和恢复

先固定快照、检查路径并收集选择，再暂存并校验全部下载。重新核对本地文件后，将覆盖及删除涉及的旧文件和操作记录保存在实例 `.yagp-backups/`，然后保存忽略选择、创建声明的空目录、安装目标、清理批准文件、验证结果，最后保存成功状态。

一键更新在汉化完成后通过 `RefreshPreparedAfterTranslation` 对同一固定清单重新预检，只刷新目标身份；删除候选的集合与身份、忽略文件发生变化仍会终止，不扩大已确认范围。

备份根、实例状态及忽略文件不能通过链接重定向；资源扫描和安装也不能通过内部链接进入本地管理文件或备份。备份失败不开始目标文件修改；安装、删除或状态写入失败可能已有部分步骤完成。保留备份和操作记录供人工恢复，不自动回滚，也不自动清理历史备份。备份目录及日志字段见[手动恢复说明](USAGE.md#根据备份手动恢复)。汉化更新不属于 Patch 的备份或事务边界。

### 发布与旧版隔离

Patch main 是发布入口，清单与资源作为同一提交交付。生成器验证全部资源及空目录声明；CI 仅验证，不再生成 Release 附件。现有旧版 Release 保留，使 1.x 客户端仍读取旧协议。YAGP 2.0 公开且可下载、新 Patch 验证通过后，才提高客户端强制升级门槛。
