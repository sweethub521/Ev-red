# Ev-red

Ev-red 是基于 `RuoJi6/ARTEX` 的红队比赛后端改造包，提供：

- 严格的比赛生命周期和比赛时间窗；
- 不落盘明文的 HMAC Flag 校验、去重计分和 Ed25519 签名回执；
- 带总量/分目标硬预算与并发上限的加权公平调度；
- 绑定制品摘要、可追溯父节点和服务端签名的攻击路径证据 DAG；
- 不泄露 Flag 密文材料的 JSON / JSONL 结构化结果导出；
- 可用导出公钥离线验证的证据、Flag 回执和审计哈希链。

## 接入 ARTEX

本工作区没有 `git`/`gh`，且已连接的 GitHub 插件不提供创建仓库接口，因此这里保存的是可审查、可测试的 overlay：

1. 将 `competition/` 复制到 ARTEX 仓库根目录。
2. 将 `integration/server/competition_routes.go.template` 作为 `server/competition_routes.go`。
3. 应用 `integration/server-handler.patch`，在 ARTEX API mux 上注册比赛路由。
4. 运行 `go test ./competition`，然后运行 ARTEX 全量测试。

也可以在已检出的 ARTEX 源码旁直接运行 `bash integration/apply-overlay.sh /path/to/ARTEX` 完成以上复制和补丁步骤。

接入只增加一行路由注册。持久化数据位于 ARTEX `dataDir/competition/`，其中 `signing.key`、`state.json` 和目录权限分别为 `0600`、`0600`、`0700`。

API 与操作示例见 [docs/competition-api.md](docs/competition-api.md)，JSON 结果约束见 [docs/result.schema.json](docs/result.schema.json)，上游基线见 [UPSTREAM.md](UPSTREAM.md)。
