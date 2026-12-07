# BE-IDN-062 · 前台路由详情与在线试调

- ID: BE-IDN-062
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 1 人日
- 分支: `feat/be-idn-062-portal-route-detail`
- 依赖: BE-IDN-055 / 058（已合并）

---

## 0. 问题

前台文档只有一段 curl 骨架：

```
X-Signature: <SIGNATURE_V2>
```

用户不知道：

1. 签名怎么算（canonical 串、HMAC、base64）
2. 要调哪个接口、传什么参数
3. 无法在线试调

## 1. 路由详情

```
GET /api/v1/portal/routes/{id}
→ {
    id, code, name, method, path, route_group,
    billing_mode, price_cents, currency,
    parameters: [
      { name, in, required, type, example, description }
    ],
    sample: { query: {...}, body: {...} }
  }
```

- 本租户 + public + enabled，否则 404
- `parameters` 来源：
  - 代理路由：绑定端点的 `parameters`（已含 example/description）
  - 内置路由：按 route code 的静态说明表
    - `usage.read`：`date`（query，可选，YYYY-MM-DD）
    - `order.status`：`id`（path，必填）
- `sample`：由 example 组成，供文档展示

## 2. 在线试调

```
POST /api/v1/portal/keys/{id}/try
{ route_id, path?, query?, body? }
→ { status_code, error_code, latency_ms, response,
    truncated, test: true, billed: false, call_id }
```

规则：

- Key 必须属于当前用户（他人 404）
- 路由必须由该 Key 订阅（未订阅 403）
- 服务端用该 Key 的密钥完成 v2 签名，**不返回 secret**
- 复用 gateway 的 Try 服务（与管理员试调同一实现）
- `test=true`，不计费，但记录 `manual_test` 调用
- 响应体上限沿用 Try 的 1 MiB 截断
- 频率限制：每用户每分钟 30 次（超限 429）

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 代理路由详情 | parameters 与端点声明一致（名称/in/required/example/description） |
| 2 | 内置路由详情 | usage.read 有 date；order.status 有 id（path，必填） |
| 3 | 非公开路由 | 详情 404 |
| 4 | 试调成功 | 订阅后调用 → 200，返回上游响应，test=true、billed=false |
| 5 | 未订阅 | 试调 → 403 |
| 6 | 他人 Key | 试调 → 404 |
| 7 | 不泄露 | 响应与日志无 secret |
| 8 | 限流 | 超过 30 次/分钟 → 429 |
| 9 | 不计费 | 试调后账户余额与 month_spent 不变 |
| 10 | 契约 | OpenAPI 双向一致；verify |

## 4. Codex prompt

```
实现 docs/tasks/BE-IDN-062-portal-route-detail.md。

分支：feat/be-idn-062-portal-route-detail（从最新 main f62dd37 开）

必读：本卡、internal/modules/portal/（routes.go/routes_http.go/service.go）、
internal/modules/gateway/observation_types.go（TryInput/TryResult）、
internal/modules/gateway/try.go、
internal/bootstrap/（gateway_portal_routes.go、gateway_observation_store.go）、
api/openapi/portal.yaml

改动：
1. GET /portal/routes/{id}：详情 + parameters + sample
2. POST /portal/keys/{id}/try：所有权 + 订阅校验 + 复用 Try
3. 内置路由参数静态说明表
4. 限流 30/min
5. OpenAPI 更新

约束：
- 不返回 secret
- 试调不计费、不改变余额
- 不重复实现签名逻辑

验收按卡片 §3 十条逐条贴证据：
- 第 1、2 条贴参数 JSON
- 第 4、5、6、9 条贴状态码与余额前后
完成后停下报告，不要做前端。
```
