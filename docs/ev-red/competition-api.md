# Ev-red 比赛 API

所有端点都挂在 ARTEX 原有的 `/api` 鉴权层下。比赛状态只有 `draft → running → finished`；Flag、证据和调度写入仅在 `running` 状态开放。

## 创建并开始比赛

`POST /api/competition/matches`

```json
{
  "match": {
    "id": "finals-2026",
    "name": "Finals 2026",
    "rules": {"require_evidence_for_flag": true},
    "budget": {
      "total_credits": 1000,
      "max_concurrent": 4,
      "default_lease_ttl_seconds": 300
    },
    "targets": [
      {
        "id": "alpha",
        "name": "Alpha",
        "scope": ["alpha.example"],
        "weight": 2,
        "credit_limit": 600,
        "max_concurrent": 2
      }
    ]
  },
  "flags": [
    {
      "id": "alpha-web",
      "target_id": "alpha",
      "challenge_id": "web",
      "value": "flag{server-side-secret}",
      "points": 100
    }
  ]
}
```

Flag 明文只在该请求中出现。服务端仅保存带比赛、目标和题目绑定的 HMAC-SHA256，不会把明文写入状态文件或导出。

开始与结束：

- `POST /api/competition/matches/{id}/start`
- `POST /api/competition/matches/{id}/finish`

## Flag 可信校验

`POST /api/competition/matches/{id}/flags`

```json
{"target_id":"alpha","challenge_id":"web","flag":"flag{server-side-secret}"}
```

成功响应包含 Ed25519 签名回执、不可逆指纹、得分和重复提交标记。Flag 校验使用 HMAC-SHA256 与恒定时间比较；同一 Flag 只首次计分。启用 `require_evidence_for_flag` 后，正确 Flag 会进入 `accepted_pending_evidence`，直到该目标出现从根步骤可达的 `objective`/`flag` 终点证据链。

## 攻击路径证据

`POST /api/competition/matches/{id}/evidence`

```json
{
  "target_id": "alpha",
  "parent_ids": ["ev_previous"],
  "from_asset": "alpha.example",
  "to_asset": "admin-panel",
  "technique": "credential-access",
  "summary": "replayed the captured administrator session",
  "outcome": "flag",
  "artifacts": [
    {
      "uri": "traffic://exchange/42",
      "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "media_type": "application/http",
      "size": 512
    }
  ]
}
```

证据是只追加 DAG：父节点必须已存在且属于同一目标，因此天然无环。每个步骤包含规范化内容摘要和服务端 Ed25519 签名；导出方可使用结果包中的公钥检测内容篡改。实际制品由 `uri + sha256 + size` 绑定。

## 多目标硬预算调度

### 原生 ARTEX 比赛任务

原有 `POST /api/tasks` 现在支持比赛模式：

```json
{
  "name": "Alpha 红队任务",
  "description": "对授权的 Alpha 靶标执行评估",
  "goal": "获取 Flag 并提交完整证据链",
  "mode": "competition",
  "competition": {
    "match_id": "finals-2026",
    "target_id": "alpha",
    "budget_credits": 100,
    "priority": 10
  }
}
```

绑定信息与任务一起写入 ARTEX 原有 `tasks` 表。任务创建后会完成正常的资产/意图播种，但保留在原有持久化准入队列；只有 `/scheduler/next` 为其工作项授予有效租约后才允许进入 Engine。租约过期、比赛结束或租约失效时，未启动任务不会被普通并发调度器绕过预算门槛。

1. `POST /api/competition/matches/{id}/work` 入队工作：

   ```json
   {"target_id":"alpha","kind":"recon","cost":20,"priority":10,"payload":{"task_id":"123"}}
   ```

2. `POST /api/competition/matches/{id}/scheduler/next` 获取租约，可传 `{"ttl_seconds":120}`。
3. `POST /api/competition/matches/{id}/leases/{leaseID}/renew` 使用 `{"ttl_seconds":120}` 续期。
4. `POST /api/competition/matches/{id}/leases/{leaseID}/complete` 结算：

   ```json
   {"actual_cost":18,"success":true,"note":"completed by worker-2"}
   ```

调度器按 `已用+已预留 / weight` 选择服务最少的目标，再按目标内优先级和入队时间选择工作。总预算、目标预算、总并发和目标并发均为硬限制。实际成本不得超过租约预留；超时租约会释放预留并将工作重新入队。原生 ARTEX 比赛任务会自动续租，服务重启后恢复心跳；任务进入终态时以预留值做保守结算，避免长任务被重复调度或低估资源消耗。

预算快照：`GET /api/competition/matches/{id}/budget`。

## 结构化导出

- `GET /api/competition/matches/{id}/export?format=json`
- `GET /api/competition/matches/{id}/export?format=jsonl`
- `GET /api/competition/matches/{id}/export?format=sarif`

JSON 使用 `ev-red.results/v1` 信封；JSONL 依次输出 `manifest`、`target`、`flag`、`evidence`、`work`、`lease`、`audit` 记录。SARIF 2.1 将已签名攻击路径映射为 `codeFlows`，制品映射为 `artifacts`，Flag 回执映射为不含明文的结果。导出包含 Ed25519 公钥，但不含 Flag 明文、Flag HMAC 定义或私钥。`competition.VerifyBundle` 可离线校验 Flag 回执、证据签名、目标得分、预算不变量和审计哈希链。

Web 控制台入口为 `/function/competition`，可创建/启动/结束比赛、查看预算、创建原生比赛任务、触发下一项调度并下载三种结构化结果。
