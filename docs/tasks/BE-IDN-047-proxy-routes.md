# BE-IDN-047 · 代理路由：把接入端点发布为对外 API

- ID: BE-IDN-047
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 2.5 人日
- 分支: `feat/be-idn-047-proxy-routes`
- 依赖: BE-IDN-037 / 044 / 045（接入端点、请求头、契约）
- 依据: `docs/design/gateway-proxy-routes.md`

---

## 0. 事实核对

```
1) 网关能力是代码静态注册（gateway/registry.go:15-20）
   Capabilities() = order.status、usage.read 两条
2) 路由匹配走 matchCapability(r)，不在数据库里按路径查
3) api_route 列（information_schema）
   id,tenant_id,code,name,capability,method,path,route_group,visibility,
   status,billing_mode,version,created_by,created_at,updated_at,
   price_cents,units_per_call,currency
   → 无 route_type / integration_id / endpoint_id
4) 网关执行入口：open_http.go ServeHTTP → matchCapability → auth → order()
   → 只有内置 handler
```

结论：需要「数据驱动路由 + 代理执行」两处改造，不只是加字段。

## 1. 改动

### 1.1 表（迁移 000047）

```sql
ALTER TABLE api_route
  ADD COLUMN route_type text NOT NULL DEFAULT 'native'
    CHECK (route_type IN ('native','proxy')),
  ADD COLUMN integration_id bigint REFERENCES integration(id),
  ADD COLUMN endpoint_id bigint REFERENCES integration_endpoint(id);

CREATE UNIQUE INDEX api_route_tenant_method_path
  ON api_route (tenant_id, method, path);
```

已有两条内置路由自动为 `native`。

### 1.2 路由保存校验

- `native`：`capability` 必须是 `Capabilities()` 中已注册的 code；
  禁止绑定 integration/endpoint
- `proxy`：`integration_id`、`endpoint_id` 必填且属于本租户；
  端点 `status='active'`；**方法必须与端点一致**
- 路径：以 `/open/v1/` 开头；同一租户 `(method, path)` 唯一 → 409
- `route_type` 创建后不可修改（PUT 传不同值 → 400）
- 错误消息具体化（参考 BE-IDN-045）：
  - `代理路由必须选择接入定义与端点`
  - `端点方法 POST 与路由方法 GET 不一致`
  - `路径 /open/v1/x 已被路由 usage.read 使用`

### 1.3 动态匹配

`matchCapability` 改为：

1. 按 `(method, path)` 在 `api_route` 查询（`visibility='public' AND status='enabled'`，
   路径支持 `:param` 段）
2. 未命中 → 现有 `RouteUnavailable`（404）
3. 命中后进入现有鉴权 → 授权检查 → 按 `route_type` 分派

要求：

- 查询结果进请求上下文，避免鉴权后重复查库（现有 `order()` 会再取一次，可复用）
- 内置 capability 路径与代理路由冲突时，保存阶段就拒绝（1.2）

### 1.4 代理执行

新增 `gateway/proxy.go`：

```go
func (h *OpenHandler) proxy(w, r, traceID, requestID, principal, route)
```

流程：

1. 读取路由绑定的接入定义与端点（含 headers、参数声明）
2. 校验客户端参数：
   - 路径参数：按对外路径 `:name` → 端点 `{name}` 同名
   - query：只接受端点声明；未知 → 400 `参数 x 未在端点中声明`
   - body（POST/PUT/PATCH）：只接受声明为 body 的字段；未知 → 400
   - 必填缺失 → 400
3. 复用接入模块的渲染、头合并、认证、`netguard`、超时
   - `oauth2_client` → 501 `该认证方式暂不支持代理`
4. 响应：
   - 上游 2xx → 200 `{code:0,data:<上游 JSON>}`
   - 上游非 2xx → 502 / 80201，`data.upstream_status`
   - 超时/网络 → 502 / 80202
   - 响应体 > 1 MiB → 502 / 80203（**不截断**）
   - 上游非 JSON → `data.raw` 字符串（≤1 MiB）
5. 计费与配额沿用现有 `CallService`（开始/结束、计量、日志）
6. 日志：状态码、耗时、字节数、上游状态；**不记 URL 查询值/请求体/响应体**

### 1.5 管理端返回

`GET /admin/api-routes` 每条增加：

```json
{ "route_type": "proxy",
  "integration_id": 32, "integration_name": "遇见Api",
  "endpoint_id": 25, "endpoint_code": "jiexi" }
```

内置路由这些字段为 null。

### 1.6 契约

- OpenAPI：新增字段与错误码
- 公开 OpenAPI（gateway.yaml）不列出动态代理路径（租户自定义）

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 内置路由兼容 | 既有 order.status 调用行为不变 |
| 2 | 代理路由创建 | 绑定接入+端点 → 201；列表返回上游名称 |
| 3 | 类型不可改 | PUT 改 route_type → 400 |
| 4 | 方法不一致 | 端点 POST、路由 GET → 400 且消息指明 |
| 5 | 路径冲突 | 与内置路由同路径 → 409 |
| 6 | 参数白名单 | 传未声明 query → 400 并指明参数名 |
| 7 | 必填缺失 | 缺必填 → 400 |
| 8 | 成功透传 | 上游 200 JSON → 200 `{code:0,data:...}` |
| 9 | 上游错误 | 上游 500 → 502 / 80201，含 upstream_status |
| 10 | 上游超时 | 慢上游 → 502 / 80202 |
| 11 | 响应过大 | 上游 2 MiB → 502 / 80203，不截断 |
| 12 | 鉴权 | 无授权客户端调用代理路由 → 403（与内置一致） |
| 13 | 计费 | metered 代理路由产生 api_call_meter 记录 |
| 14 | 不落库 | 日志与库中无查询值/请求体/响应体 |
| 15 | oauth2 | 配置 oauth2_client 的接入被代理 → 501 |
| 16 | 契约 | OpenAPI 双向一致 |
| 17 | 全量 | `verify` 通过 |

## 3. 不做

- 字段重写、多上游聚合、缓存、流式
- 上游 OAuth2

## 4. Codex prompt

```
实现 docs/tasks/BE-IDN-047-proxy-routes.md。

分支：feat/be-idn-047-proxy-routes（从最新 main 226beda 开）

必读：本卡 §0、docs/design/gateway-proxy-routes.md、
internal/modules/gateway/（registry.go、open_http.go、call.go）、
internal/modules/integration/（sync_adapter.go 的渲染与认证、headers 合并）、
migrations/ 最新编号

改动：
1. 迁移 000047：api_route.route_type/integration_id/endpoint_id + 唯一索引
2. 保存校验：native/proxy 分支、方法一致、路径冲突、类型不可改
3. 动态匹配：按 method+path 查库（支持 :param），鉴权后按类型分派
4. 代理执行：参数白名单 → 渲染 → 认证/头 → netguard → 响应信封
5. 计费与日志沿用现有；不记录敏感内容
6. 管理端列表返回上游字段；OpenAPI 更新

约束：
- 不改内置路由行为
- 不新增第三方依赖
- 响应超过 1 MiB 报错，不截断

验收按卡片 §2 十七条逐条贴证据：
- 第 8、9 条贴上游与网关两侧响应
- 第 14 条贴数据库/日志检查
完成后停下报告，不要做前端。
```
