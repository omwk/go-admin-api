# 网关代理路由（API 聚合平台）

- 日期：2026-12-02
- 背景：产品定位是 **API 聚合平台**——用户配置第三方 API（接入定义 + 端点），
  再以我们自己的接口对外提供，按调用计费。
- 现状：网关路由只能发布**代码里注册的 capability**
  （`gateway/registry.go: Capabilities()` 仅两条：order.status、usage.read），
  管理端无法把「接入端点」变成对外路由。

---

## 1. 目标

```
客户端 → 我们的网关 /open/v1/<自定义路径>
       → 鉴权（我们的 key/签名）→ 配额/计费
       → 按路由绑定，调用上游接入端点（带上游凭据）
       → 返回统一响应
```

管理员在「开放平台 → 路由」里可以：

- 选择类型：内置（native）/ 代理（proxy）
- 代理类型选择「接入定义 + 端点」
- 设置对外路径、方法、计费方式、可见性

## 2. 数据模型

`api_route` 增加：

```sql
route_type      text NOT NULL DEFAULT 'native' CHECK (route_type IN ('native','proxy'))
integration_id  bigint NULL REFERENCES integration(id)
endpoint_id     bigint NULL REFERENCES integration_endpoint(id)
```

约束：

- `native`：`integration_id`、`endpoint_id` 必须为空，`capability` 必须是已注册 code
- `proxy`：两者必填，`capability = code`（不再要求代码注册）
- 同一租户内 `(method, path)` 唯一（代理路由尤其需要）
- 端点必须 `status='active'` 且 `resource` 为空或无关
  （同步资源端点也可以被代理，二者不冲突）

## 3. 路由匹配

现状：`matchCapability(r)` 用静态 capability 列表匹配方法+路径。

改为：

1. 先按 `(method, path_pattern)` 在 `api_route` 中查找（只查 `visibility='public' AND status='enabled'`）
2. 命中后鉴权（AppID/签名/IP 白名单）
3. 校验客户端是否被授权该路由（现有 `RouteGranted`）
4. 按 `route_type` 分派：
   - `native` → 现有 handler
   - `proxy` → 新增代理执行

路径模式与现有风格一致：`/open/v1/video/:id`。

## 4. 代理执行

### 4.1 参数

- 对外路径中的 `:name` 与端点 `path` 中的 `{name}` 按**同名**映射
- 查询参数：只接受端点声明的 `in=query`
- 请求体：只接受端点声明的 `in=body`（JSON 对象）
- 未声明的参数 → `400`，消息指明参数名
- 必填缺失 → `400`

### 4.2 上游调用

复用接入模块已有能力：

- 渲染路径/查询/模板
- 合并接入头与端点头
- 注入认证（api_key / bearer / basic）
- `netguard` 钉扎出站
- 超时取接入定义 `timeout_ms`
- `oauth2_client` 暂不支持代理（返回 501）

### 4.3 响应（**待确认，推荐 A**）

**方案 A：统一信封（推荐）**

```
上游 2xx  → 200 { "code": 0, "message": "ok", "data": <上游 JSON>, "trace_id": "..." }
上游非 2xx → 502 { "code": 80201, "message": "上游服务返回错误",
                   "data": { "upstream_status": 500 }, "trace_id": "..." }
上游超时/网络 → 502 { "code": 80202, "message": "上游服务不可用" }
响应过大 → 502 { "code": 80203, "message": "上游响应过大" }
```

**方案 B：透传**

原样返回上游状态码与响应体，不包信封。

选择 A 的理由：客户端只面对一种响应结构，计费/错误/trace 一致；
上游状态码通过 `data.upstream_status` 暴露，不丢信息。

### 4.4 大小与超时

- 响应上限 1 MiB；超限直接报 80203，**不截断**（截断会产生非法 JSON）
- 上游超时 = 接入 `timeout_ms`（1–60 秒）
- 不缓存、不重试（重试会放大计费与副作用风险）

### 4.5 计费与日志

- 沿用现有网关计费与配额（按路由 price/units）
- `api_call_log` 记录：状态码、耗时、字节数、上游状态（放 `error_code` 或新增列）
- **不记录**上游请求 URL 的查询值、请求体、响应体

## 5. 接口变更

```
POST /admin/api-routes
  { code, name, route_type, integration_id?, endpoint_id?,
    method, path, route_group, visibility, billing_mode,
    price_cents, units_per_call, currency }
PUT  /admin/api-routes/{id}   同上（route_type 创建后不可改）
GET  /admin/api-routes        返回 route_type、integration_name、endpoint_code
```

校验错误消息具体化（沿用 BE-IDN-045 的做法）：

- `代理路由必须选择接入定义与端点`
- `端点方法 POST 与路由方法 GET 不一致`
- `路径 /x 已被路由 code 使用`

## 6. 前端

路由表单：

```
类型   [内置接口] [代理上游]
内置：能力下拉（现有）
代理：接入定义下拉 → 端点的下拉（显示 code + 方法 + 路径）
路径   自动建议 /open/v1/<endpoint code>，可改
```

列表新增「类型」「上游」列。

## 7. 不做

- 上游响应字段重写/裁剪
- 多上游聚合（fan-out）
- 缓存
- WebSocket / 流式代理
- 上游 OAuth2

## 8. 已确认（2026-12-02）

1. 响应格式：**A 统一信封**
   - 上游 2xx → `{code:0,data:<上游 JSON>}`
   - 上游非 2xx → 502 / 80201 + `data.upstream_status`
   - 超时/网络 → 502 / 80202；响应过大 → 502 / 80203
2. 与内置 capability 同路径：**禁止**，保存时 409
3. 重试：不做；缓存：不做；oauth2 上游：501
