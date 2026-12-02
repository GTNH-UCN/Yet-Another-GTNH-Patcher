此夹具由 `GTNH-UCN/GTNH2026-Patch` 的 `scripts/build_release.py` 生成，tag 为 `build-contract-1`。

源快照只有 `mods/ysmu-3.1__yagp__.jar` 与 `config/test.cfg` 两个微型测试文件；jar 内容仅用于协议测试，不是可运行模组。测试保留生成器输出的路径、SHA-256、大小与附件命名，仅把下载主机替换成本地 HTTP 服务，验证清单读取、首次安装、重复同步和单文件损坏修复。
