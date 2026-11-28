# BE-IDN-037 · 对内 API 接入二期：端点、调试与调用日志

- ID: BE-IDN-037
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 2 人日
- 分支: `feat/be-idn-037-integration-endpoints`
- 依赖: BE-IDN-035 / 036（已合并，迁移 42）
- 依据: `docs/design/integration-design.md` §3–§5

---

## 0. 事实核对

```
1) integration 表现有列
   id,tenant_id,name,base_url,auth_type,auth_config_enc,auth_nonce,auth_key_version,
   timeout_ms,retry_max,qps_limit,status,extra,created_by,created_at,updated_at

2) 端点表与调用日志表
   information_schema: integration% → 仅 integration 一张

3) 权限码（registry.go:15-17）
   integration:list / integration:manage / integration:debug
   → 无 integration:call:read

4) 已登记审计 action（audit-events.md:40-45）
   integration.create / credential.reveal / credential.update /
   delete / test / update
   → 无 endpoint.* 与 integration.debug

5) netguard 导出函数（netguard.go）
   Validate(ctx, raw, allowLocal) (*url.URL, error)
   ValidateWithLookup(...)、DialContext、DialContextScheme
```

## 1. 已确认的决策

| 问题 | 决定 |
|---|---|
| 调试是否允许自由编辑请求 | **不允许**。只能按端点声明的参数填值 |
| 调试响应是否保存 | **不保存**。只记录状态码/耗时/大小 |

## 2. 改动

### 2.1 表（迁移 000043）

```sql
CREATE TABLE integration_endpoint (
  id bigserial PRIMARY KEY,
  tenant_id bigint NOT NULL REFERENCES tenant(id),
  integration_id bigint NOT NULL REFERENCES integration(id) ON DELETE RESTRICT,
  code text NOT NULL,
  name text NOT NULL,
  method text NOT NULL CHECK (method IN ('GET','POST','PUT','PATCH','DELETE')),
  path text NOT NULL,                  -- 支持 {name} 占位，必须以 / 开头
  parameters jsonb NOT NULL DEFAULT '[]'::jsonb,
  body_template jsonb,                 -- 仅 POST/PUT/PATCH；用 {{name}} 占位
  response_sample jsonb,               -- 仅文档用途
  pagination_mode text NOT NULL DEFAULT 'none' CHECK (pagination_mode IN ('none','cursor','offset')),
  cursor_path text,                    -- 如 data.page.next
  offset_param text,                   -- 如 page
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, integration_id, code)
);

CREATE TABLE integration_call_log (
  id bigserial PRIMARY KEY,
  tenant_id bigint NOT NULL REFERENCES tenant(id),
  integration_id bigint NOT NULL,
  endpoint_id bigint NOT NULL,
  caller text NOT NULL CHECK (caller IN ('debug','sync')),
  status_code int NOT NULL,
  latency_ms int NOT NULL,
  req_bytes int NOT NULL DEFAULT 0,
  resp_bytes int NOT NULL DEFAULT 0,
  error_code text,
  trace_id text,
  called_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX integration_call_log_scope ON integration_call_log (tenant_id, integration_id, called_at DESC);
```

`parameters` 形如：

```json
[{ "name": "order_id", "in": "path", "required": true, "type": "string" },
 { "name": "page", "in": "query", "required": false, "type": "number", "example": "1" },
 { "name": "status", "in": "body", "required": false, "type": "string" }]
```

`body_template` 形如 `{"status": "{{status}}", "limit": 20}`；只替换 `{{...}}` 占位，其余结构固定。

### 2.2 接口

```
GET    /admin/integrations/{id}/endpoints
POST   /admin/integrations/{id}/endpoints
GET    /admin/integrations/{id}/endpoints/{eid}
PUT    /admin/integrations/{id}/endpoints/{eid}
DELETE /admin/integrations/{id}/endpoints/{eid}       软删（status=deleted）
POST   /admin/integrations/{id}/endpoints/{eid}/debug
GET    /admin/integration-calls
```

### 2.3 调试语义

请求：

```json
{ "values": { "order_id": "A-1", "page": 2 } }
```

规则：

1. `values` 的键必须是端点声明的参数名；**多传、少传必填、类型不符 → 400**
2. 渲染：
   - `path` 中的 `{name}` 用 `url.PathEscape` 替换
   - `in=query` 的参数拼到查询串（`url.Values` 编码）
   - `in=body` 的参数替换 `body_template` 中同名 `{{name}}`，按声明类型转成 JSON 值
3. 认证按接入定义的 `auth_type` 附加：
   - `none` / `api_key` / `bearer` / `basic` 支持
   - **`oauth2_client` → 422「暂不支持在线调试」**（三期做 token 获取）
4. 出站仍走 `netguard`：`Validate` 校验 URL，`DialContextScheme` 钉扎解析结果
5. 响应：

```json
{ "status_code": 200, "latency_ms": 420,
  "response": { "...": "..." }, "truncated": false,
  "request": { "method": "GET", "path": "/v1/orders/A-1" } }
```

- 响应体解析 JSON 失败时返回 `response_text`（字符串），仍是截断后的
- 超过 64 KB 截断并置 `truncated=true`
- `request` 只回路径，**不回查询值、不回请求头**（避免回显密钥）
- 不保存响应体

### 2.4 调用日志

- 每次调试写一条 `caller=debug`：状态码、耗时、请求/响应字节数、trace_id
- **不记录 URL、查询值、请求体、响应体、请求头**
- 查询接口：

```
GET /admin/integration-calls
  ?integration_id=&endpoint_id=&status=success|failed&from=&to=&page=&page_size=
→ { list:[{ id, integration_name, endpoint_code, caller, status_code,
            latency_ms, req_bytes, resp_bytes, error_code, trace_id, called_at }],
    total, page, page_size }
```

- 默认最近 24 小时，最长 30 天
- 成功 = 2xx

### 2.5 权限与审计

- 新增 `integration:call:read`（登记 registry 与 seed 投影）
- 端点写操作使用 `integration:manage`；调试使用 `integration:debug`；日志使用 `integration:call:read`
- 新增审计（**先登记**）：
  `integration.endpoint.create` / `.update` / `.delete` / `integration.debug`
- `integration.debug` 的 before/after 只记 `endpoint_id`、`status_code`、`latency_ms`，不含响应

### 2.6 删除与引用

- 删除接入定义时，若存在未删除端点 → 409（二期起生效）
- 删除端点用软删；调用日志保留（仅存元数据）

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 端点 CRUD | 创建/列表/详情/更新/软删；code 重复 409 |
| 2 | 路径渲染 | `{id}` 正确替换并 URL 转义（含 `../` 与空格） |
| 3 | 查询参数 | 只拼 `in=query` 的参数，编码正确 |
| 4 | 请求体 | `body_template` 占位替换，结构不变；类型按声明转换 |
| 5 | 参数校验 | 未知参数 / 缺必填 / 类型错 → 400 |
| 6 | 认证 | api_key/bearer/basic 实际发送（测试服务器回显校验） |
| 7 | oauth2 | 调试返回 422，提示暂不支持 |
| 8 | SSRF | 接入定义指向私网时调试 400（netguard 拦截） |
| 9 | 截断 | >64 KB 响应截断，`truncated=true` |
| 10 | 不落库 | 调试后检查数据库与日志，无响应体/请求体 |
| 11 | 调用日志 | 每次调试一条，字段正确；含 4xx/5xx 也记录 |
| 12 | 日志筛选 | 按接入/端点/状态/时间过滤正确；默认 24h；超 30 天 400 |
| 13 | 删除约束 | 有端点时删除接入定义 → 409 |
| 14 | 租户隔离 | 跨租户端点与日志 → 404 |
| 15 | 权限 | 无 debug 权限调 `/debug` → 403；无 call:read 查日志 → 403 |
| 16 | 审计登记 | 四个新 action 已登记，一致性测试通过 |
| 17 | 契约 | OpenAPI 双向一致 |
| 18 | 全量 | `verify` 通过 |

## 4. 不做

- OAuth2 token 获取（三期）
- 同步引擎调用（三期）
- 响应体留存、请求重放
- 自由编辑 URL / 请求体

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-037-integration-endpoints.md。

分支：feat/be-idn-037-integration-endpoints（从最新 main abb449d 开）

必读：本卡 §0 事实核对、docs/design/integration-design.md §3-§5、
internal/modules/integration/（service/connectivity/http 分层）、
internal/kernel/netguard/netguard.go、
internal/modules/identity/permission/registry.go、
docs/design/audit-events.md

改动：
1. 迁移 000043：integration_endpoint、integration_call_log
2. 端点 CRUD（软删、code 唯一、参数与 body 模板校验）
3. 调试接口：只接受声明参数；渲染 path/query/body；netguard 出站；
   api_key/bearer/basic 生效；oauth2_client 422；响应 64KB 截断
4. 调用日志：只记元数据；查询接口含筛选与分页
5. 权限 integration:call:read；审计 4 个 action（先登记）
6. 删除接入定义时存在端点 → 409
7. OpenAPI integration.yaml 扩展

约束：
- 不保存请求体/响应体/URL/请求头
- 调试不允许自由构造请求
- 测试用 httptest 服务器 + allowLocal=true，不要访问真实外网

验收按卡片 §3 十八条逐条贴证据：
- 第 10 条贴数据库与日志检查结果（证明无 body）
- 第 6 条贴测试服务器收到的认证头
- 第 8 条贴 netguard 拦截的 400
完成后停下报告，不要做前端。
```
