# BE-IDN-055 · 用户前台 API（自助 Key / 钱包 / 用量）

- ID: BE-IDN-055
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 2 人日
- 分支: `feat/be-idn-055-portal-api`
- 依赖: BE-IDN-054（账户钱包，必须先合并）
- 依据: `docs/design/refactor-account-billing-portal.md` §3

---

## 0. 前提

```
用户 = sys_user
账户 = billing_account（1:1 用户，054 已建）
Key = api_client（归属账户）
```

前台接口**只要求登录**，不做权限码校验，数据范围严格限定为本人。

## 1. 接口（`/api/v1/portal`）

### 1.1 账户与钱包

```
GET  /portal/account
→ { account_id, name, currency, status,
    balance_cents, frozen_cents,
    month_spent_cents, key_count }

GET  /portal/wallet/txns?page=&page_size=
→ { list:[{ type, amount_cents, balance_after_cents, call_id,
            occurred_at, app_id }], total }

POST /portal/redeem { code }
→ { balance_cents }
```

- 账户惰性创建（首次访问时建账户 + 钱包）
- 兑换码复用 `billing.Redeem`，充入本人账户钱包
- 兑换失败（已用/过期/不存在）统一返回 `兑换码无效`，不区分原因

### 1.2 我的 Key

```
GET  /portal/keys
→ [{ id, app_id, name, status,
     spend_limit_daily_cents, spend_limit_monthly_cents,
     month_spent_cents, last_used_at, created_at }]

GET /portal/keys/{id}
→ 本人 Key 的同一份元数据

POST /portal/keys { name, ip_whitelist? }
→ 201 { client:{...}, key:{ id, secret, prefix } }   -- 明文仅一次

PATCH /portal/keys/{id} { status?, spend_limit_daily_cents?, spend_limit_monthly_cents? }
→ 200 client

POST /portal/keys/{id}/secrets
→ 201 { id, secret, prefix }    -- 轮换，明文仅一次

POST /portal/keys/{id}/secrets/{sid}/revoke
→ 204
```

规则：

- 只能操作 `owner_user_id = 当前用户` 的 Key；他人 → 404
- 自助创建上限：每人最多 10 个 active Key，超出 → 409
- Key 名 ≤100，租户内同一账户唯一
- 限额：`0` 表示不限；不能为负
- 状态只允许 `active` / `suspended`
- 明文密钥不落日志；响应 `Cache-Control: no-store`
- 签发响应中的密钥 `id` 用于吊销路径的 `sid`。同一幂等键重试签发返回 `{ delivered: true }`。

### 1.3 我的用量

```
GET /portal/usage?from=&to=&page=&page_size=
→ { list:[{ id, route_code, method, path, status_code,
            latency_ms, cost_cents, called_at, trace_id }], total }

GET /portal/usage/summary?from=&to=
→ { total_calls, success_rate, p95_latency_ms, cost_cents }
```

- 复用观测查询，但 scope 强制 `owner_user_id = 当前用户`
- 默认最近 7 天，最长 30 天
- 不含请求/响应体

## 2. 实现要点

- 新增 `internal/modules/portal`（handler + service），或复用 gateway/billing service
- 路由组：`/api/v1/portal` + `identity.JWTAuth`，**无 RequirePerm**
- 所有权校验集中在一个 helper：`requireOwnedClient(ctx, tenant, user, id)`
- Key 创建/轮换复用现有 gateway 生命周期服务，避免复制密钥生成逻辑
- 账户惰性创建放在 billing service，唯一约束兜底并发

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 账户惰性创建 | 首次 GET account → 200，账户与钱包存在，余额 0 |
| 2 | 自助建 Key | POST keys → 201，返回一次明文；列表中 app_id 可见 |
| 3 | 明文一次 | 再次 GET 列表不含 secret；轮换返回新明文 |
| 4 | 上限 | 第 11 个 Key → 409 |
| 5 | 所有权 | 用户 A 操作 B 的 Key → 404（GET/PATCH/rotate/revoke） |
| 6 | 限额修改 | PATCH 设置限额 → 生效；负数 → 400 |
| 7 | 兑换 | 有效码 → 余额增加；重复兑换 → 400 统一文案 |
| 8 | 用量范围 | 只返回自己 Key 的调用；他人 trace 不可见 |
| 9 | 统计 | summary 与列表口径一致 |
| 10 | 无权限码 | 无任何 RBAC 权限的普通用户可完整使用 |
| 11 | 不泄露 | 密钥不写日志；响应 no-store |
| 12 | 契约 | OpenAPI 新增 portal 文档 |
| 13 | 全量 | `verify` 通过 |

## 4. 不做

- 注册/登录（用现有身份系统）
- 在线支付
- 团队账户（多用户共享）
- 前台页面（P3）

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-055-portal-api.md。

分支：feat/be-idn-055-portal-api（从 BE-IDN-054 合并后的 main 开）

必读：本卡、docs/design/refactor-account-billing-portal.md §3、
internal/modules/gateway/（client 生命周期与 secret）
internal/modules/billing/（Redeem、account 钱包）
internal/modules/gateway/observation*.go（复用范围过滤）

改动：
1. /api/v1/portal 路由组（JWTAuth，无权限码）
2. account / wallet txns / redeem
3. keys 列表、创建、更新限额与状态、轮换、吊销
4. usage 列表与 summary（强制本人范围）
5. 所有权 helper、每人 10 个 Key 上限
6. OpenAPI portal 文档

约束：
- 数据范围严格本人
- 密钥明文仅一次，no-store，不写日志
- 不做权限码校验

验收按 §3 十三条逐条贴证据：
- 第 2、3 条贴创建与列表（证明无明文）
- 第 5 条贴他人 Key 的 404
完成后停下报告，不要做前端。
```
