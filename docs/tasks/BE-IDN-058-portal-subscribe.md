# BE-IDN-058 · 前台自助订阅路由

- ID: BE-IDN-058
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 1 人日
- 分支: `feat/be-idn-058-portal-subscribe`
- 依赖: BE-IDN-055 / 057（已合并）

---

## 0. 问题（实测）

```
管理员给 portal 用户创建的 Key 授权路由 → 404
原因：GrantRoute 要求 client.OwnerUserID == actor.UserID
前台又没有订阅入口
```

结果：用户能建 Key、能充值，**却无法让它调用任何 API**。

## 1. 设计

订阅在 **Key 级**（与现有 `api_client_route` 一致）：

```
用户 → Key → 订阅公开路由（public + enabled）
```

不新增表，复用现有授权记录；计费/配额沿用网关逻辑。

## 2. 接口（`/api/v1/portal`，仅登录）

```
GET  /portal/routes
→ [{ id, code, name, method, path, route_group, billing_mode,
     price_cents, units_per_call, currency }]
  只返回 public + enabled 且属于本租户的路由

GET  /portal/keys/{id}/routes
→ [{ grant_id, route_id, route_code, route_name, method, path,
     status, quota_daily, quota_monthly }]

POST /portal/keys/{id}/routes { route_id }
→ 201 授权（status=active，quota=0 不限）

DELETE /portal/keys/{id}/routes/{grant_id}
→ 204
```

规则：

- Key 必须属于当前用户；否则 404
- 路由必须 `visibility=public AND status=enabled`；否则 400/404
- 同一 Key 重复订阅同一路由 → 409
- 授权审计沿用 `gateway.route.grant` / `gateway.route.revoke`（已登记）
- 不开放「设置配额」：额度由账户余额约束；后续套餐再放开
- 不允许订阅 `internal` 路由

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 可订阅列表 | 只含 public+enabled；internal 不出现 |
| 2 | 订阅 | POST → 201；`api_client_route` 出现记录 |
| 3 | 调用 | 用该 Key 签名调用已订阅路由 → 200 |
| 4 | 重复订阅 | 409 |
| 5 | 退订 | DELETE 204；再调用 → 403 |
| 6 | 他人 Key | 订阅/退订均 404 |
| 7 | internal 路由 | 订阅 → 404（不泄露存在性） |
| 8 | 审计 | 订阅/退订各一条 gateway.route.* |
| 9 | 契约 | OpenAPI 双向一致 |
| 10 | 全量 | `verify` 通过 |

## 4. 不做

- 账户级订阅（多 Key 共享订阅）——后续
- 用户自定义配额/套餐
- 审批流

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-058-portal-subscribe.md。

分支：feat/be-idn-058-portal-subscribe（从最新 main c0d2c22 开）

必读：本卡、internal/modules/portal/（keys ownership helper）、
internal/bootstrap/gateway_routes.go（GrantRoute/RevokeGrant 的 owner 校验）、
internal/modules/gateway/（grant 审计 action）、api/openapi/portal.yaml

改动：
1. GET /portal/routes（public+enabled，本租户）
2. GET/POST/DELETE /portal/keys/{id}/routes
3. 所有权、可见性、重复订阅校验
4. 审计沿用 gateway.route.grant / revoke
5. OpenAPI 更新

约束：
- 复用现有授权表与网关校验
- 不开放配额设置
- 不返回 internal 路由

验收按卡片 §3 十条逐条贴证据：
- 第 3 条贴真实签名调用 200
- 第 5 条贴退订后 403
完成后停下报告，不要做前端。
```
