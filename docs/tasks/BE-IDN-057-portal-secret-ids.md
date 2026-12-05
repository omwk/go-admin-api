# BE-IDN-057 · 前台 Key 列表返回密钥 ID

- ID: BE-IDN-057
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.3 人日
- 分支: `feat/be-idn-057-portal-secret-ids`
- 依赖: BE-IDN-055（已合并）

---

## 0. 问题

```
GET  /api/v1/portal/keys                     → 不含 secret id
POST /api/v1/portal/keys/{id}/secrets/{sid}/revoke  → 需要 sid
```

前台只能吊销「本次会话内创建或轮换」返回的密钥；
**已存在的历史密钥无法吊销**（页面按钮只能禁用）。

## 1. 改动

`GET /portal/keys` 每一项增加：

```json
{
  "id": 2,
  "app_id": "01M...",
  "name": "portal-key",
  "status": "active",
  "secrets": [
    { "id": 2, "prefix": "abc123", "status": "active",
      "expires_at": null, "last_used_at": "2026-12-05T07:00:00Z" },
    { "id": 1, "prefix": "def456", "status": "revoked",
      "expires_at": null, "last_used_at": null }
  ]
}
```

规则：

- 每条 Key 的 secrets 按 `status='active'` 优先、`created_at DESC` 排序
- 只返回 `id / prefix / status / expires_at / last_used_at`
- **不返回明文、不返回 hash/fingerprint**
- 租户与所有权过滤沿用现有查询（他人 404/不可见）

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 列表含 secrets | 创建 Key 后列表出现 1 条 active secret，含 id |
| 2 | 轮换 | 轮换后出现 2 条（新的 active 在前） |
| 3 | 吊销历史密钥 | 用列表中的 id 吊销非本会话密钥 → 204 |
| 4 | 吊销后状态 | 该 secret status=revoked，列表顺序不变 |
| 5 | 不泄露 | 列表无明文、无 hash；响应 no-store |
| 6 | 他人与契约 | 他人 Key 仍 404；OpenAPI 双向一致；verify |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-057-portal-secret-ids.md。

分支：feat/be-idn-057-portal-secret-ids（从最新 main 起）

必读：本卡、internal/modules/portal/（keys handler/service/store）、
internal/modules/gateway/secret.go（Secret 结构）、api/openapi/portal.yaml

改动：
1. GET /portal/keys 每项增加 secrets 数组
2. active 优先、created_at desc
3. 只返回 id/prefix/status/expires_at/last_used_at
4. OpenAPI 更新
5. 测试：轮换后两条、吊销历史 id、他人 404、无明文

约束：
- 不改吊销接口路径
- 不返回明文或 hash

验收按卡片 §2 六条逐条贴证据。
完成后停下报告，不要做前端。
```
