# BE-IDN-038 · 对内 API 三期：接入同步引擎

- ID: BE-IDN-038
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 4 人日
- 分支: `feat/be-idn-038-integration-sync`
- 依赖: BE-IDN-035 / 037 / 039 / FE-021（均合并，迁移 43）
- 依据: `docs/design/integration-design.md` §6

---

## 0. 事实核对

```
1) 平台接口（connector/types.go）
   type Platform interface {
       Code() string
       Capabilities() Capabilities
       Fetch(context.Context, Credential, FetchRequest) (FetchResult, error)
   }
   FetchRequest{Cursor, PageSize}; FetchResult{Items, NextCursor, HasMore}

2) 同步取平台的方式（internal/bootstrap/sync_runtime.go:161）
   platform, ok := platforms.Get(work.Job.PlatformCode)

3) 注册表是静态的（connector/registry.go）
   Get(code) 精确匹配，无动态解析

4) 同步必取店铺凭据（sync_runtime.go:173）
   credential, err := credentials.UseCredential(ctx, work.Access)
   → 接入型店铺没有 shop_credential 时会失败

5) 店铺必须绑定平台（source.go:19）
   shop 校验 tenant_id + id + platform_id
   → 接入型店铺必须有一行 platform 记录

6) 端点表当前列（BE-IDN-037）
   无 resource / items_path / external_id_path

7) platform.auth_type 约束（000004_shop_init.up.sql:7）
   CHECK (auth_type IN ('oauth2','api_key','cookie','session'))
   → 接入的 none/bearer/basic/oauth2_client 无法写入

8) 代码侧是否校验 platform.auth_type
   kernel/crypto/aad.go:21 的白名单只用于「店铺凭据 AAD」，不校验 platform 行
   → 扩展数据库约束即可，无需改 Go 校验
```

结论：三期不是「加一个适配器」，要动 **四处**：平台解析、凭据来源、店铺绑定、端点与同步资源的映射。

## 1. 已确认的决策

| 问题 | 决定 |
|---|---|
| 平台标识 | `platform.code = "integration:<id>"` |
| 分页终止 | 无下一游标或空页即停；重复游标由 orchestrator 终止；单次执行沿用 `Job.MaxPages` |
| 平台记录 | 接入定义创建时**自动建** platform 行；删除接入时置 `disabled`，不物理删 |
| 凭据 | 接入级凭据（integration 表），不走 `shop_credential` |

## 2. 改动

### 2.1 表（迁移 000044）

```sql
ALTER TABLE integration_endpoint
  ADD COLUMN resource text CHECK (resource IN ('product','order','inventory','category')),
  ADD COLUMN items_path text,          -- 如 data.items
  ADD COLUMN external_id_path text;    -- 如 id

CREATE UNIQUE INDEX integration_endpoint_resource
  ON integration_endpoint (tenant_id, integration_id, resource)
  WHERE resource IS NOT NULL AND status = 'active';
```

- 一个接入每个同步资源至多一个启用端点
- `items_path` 为空时默认 `data`
- 端点删除/停用后释放资源占用

| 接口 | 同步字段 |
|---|---|
| `POST /api/v1/admin/integrations/{id}/endpoints`、`PUT /api/v1/admin/integrations/{id}/endpoints/{eid}` | 接收可选的 `resource`、`items_path`、`external_id_path`；启用资源冲突返回 409 |
| `GET /api/v1/admin/integrations/{id}/endpoints`、`GET /api/v1/admin/integrations/{id}/endpoints/{eid}` | 返回已配置的同步字段 |

### 2.2 平台记录自动维护

迁移 000044 同时扩展认证类型约束（`platform.auth_type` 是元数据，无代码校验）：

```sql
ALTER TABLE platform DROP CONSTRAINT platform_auth_type_check;
ALTER TABLE platform ADD CONSTRAINT platform_auth_type_check
  CHECK (auth_type IN ('oauth2','oauth2_client','api_key','bearer','basic','cookie','session','none'));
```

down：

```sql
UPDATE platform SET auth_type='api_key'
 WHERE auth_type NOT IN ('oauth2','api_key','cookie','session');
ALTER TABLE platform DROP CONSTRAINT platform_auth_type_check;
ALTER TABLE platform ADD CONSTRAINT platform_auth_type_check
  CHECK (auth_type IN ('oauth2','api_key','cookie','session'));
```

> down 必须先把新类型归一为 `api_key`，否则恢复旧约束会失败。
> `integration:` 平台行保留（店铺可能仍引用），只是认证类型字段归一。

接入创建时：

```sql
INSERT INTO platform (code, name, auth_type, capabilities, config_schema, status)
VALUES ('integration:<id>', <name>, <auth_type>,
        '{"resources": [<启用端点的 resource>], "token_refresh": false}', '{}', 'active');
```

- 端点增删改后同步更新 `capabilities.resources`
- 接入删除 → `platform.status = 'disabled'`
- 名称变更 → 同步 `platform.name`
- 已存在同 code 时按 code 更新，不重建（保留 shop 引用）

### 2.3 动态平台解析

`connector.Registry` 增加可选的动态解析：

```go
// 新增接口，不破坏现有 Register/Get
type Resolver interface {
    Resolve(ctx context.Context, code string) (Platform, bool, error)
}
func (r *Registry) WithResolver(next Resolver)
func (r *Registry) Resolve(ctx context.Context, code string) (Platform, bool, error)
```

- `Get` 保持同步、精确匹配（现有调用不变）
- `syncFetch` 改为 `Resolve`：先查静态表，未命中再走 Resolver
- Resolver 由 integration 模块实现：解析 `integration:<id>`，按 **work.TenantID** 构造适配器

> 适配器是**每次调用构造**的（持有 tenant 与 integration），不常驻注册表。

### 2.4 凭据来源分流

`syncFetch` 中：

```
if strings.HasPrefix(platformCode, "integration:") {
    // 不调用 shop_credential；适配器自行解密 integration.auth_config_enc
} else {
    // 现有逻辑不变
}
```

- 解密用 Sealer，AAD 与一期一致（tenant:integration:id）
- 解密后立即使用，不缓存明文

### 2.5 接入适配器

`internal/modules/integration/sync_adapter.go`：

```go
type SyncAdapter struct { tenant, integration, endpoint, credentials, client }
func (a *SyncAdapter) Code() string
func (a *SyncAdapter) Capabilities() connector.Capabilities
func (a *SyncAdapter) Fetch(ctx, cred connector.Credential, req connector.FetchRequest) (connector.FetchResult, error)
```

Fetch 流程：

1. `req.Resource` → 查启用端点（无 → `ErrInvalidRequest`）
2. 渲染路径/查询：
   - `cursor` 模式：查询参数名取 `offset_param` 或默认 `cursor`，值为 `req.Cursor`
   - `offset` 模式：`offset_param`（默认 `page`），值为 `cursor` 为空时 1，否则 +1
   - `page_size` 参数按端点参数声明中 `page_size` 注入（无声明则不传）
3. 认证注入（复用一期规则：api_key / bearer / basic；oauth2 → `ErrInvalidRequest`）
4. `netguard` 钉扎出站，超时取接入定义 `timeout_ms`
5. 解析响应：
   - `items_path` 取数组（默认 `data`）
   - 每项用 `external_id_path` 取外部 ID（缺失 → 跳过并计入 `structure` 错误）
   - Payload 为该项原始 JSON
6. 下一页：
   - `cursor_path` 有值且非空 → `NextCursor`
   - 否则 `HasMore=false`
   - 空数组 → `HasMore=false`
7. orchestrator 负责检测重复游标并以 `invalid_cursor` 结束，单次执行在 `Job.MaxPages` 内让出

错误映射（复用 `connector.PlatformError`）：

| 情况 | Kind |
|---|---|
| 401/403 | `ErrAuthExpired` |
| 429 | `ErrRateLimited`（带 Retry-After） |
| 5xx / 网络 | `ErrUpstream` |
| 4xx 其它 | `ErrInvalidRequest` |

### 2.6 不落明文

- 适配器日志只记 integration_id / endpoint / status / latency
- 错误信息不含 URL 查询值、请求头

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 平台自动建 | 创建接入后 platform 表出现 `integration:<id>`，resources 与启用端点一致 |
| 2 | 资源唯一 | 同接入同资源第二个启用端点 → 409 |
| 3 | 解析 | `integration:<id>` 能解析为适配器；未知 code → 未命中 |
| 4 | 拉取 | httptest 返回 3 条订单 → FetchResult 3 条，ExternalID 正确 |
| 5 | 游标分页 | 两页数据，第一页 HasMore=true 且 NextCursor 正确，第二页结束 |
| 6 | offset 分页 | 页码递增，末页停止 |
| 7 | 空页 | 返回空数组 → HasMore=false，不报错 |
| 8 | 重复游标与分页上限 | 服务端持续返回相同的下一游标，运行以 `invalid_cursor` 结束，每次执行页数不超过 `Job.MaxPages` |
| 9 | 认证 | 适配器按接入凭据发送；未配置凭据 → ErrAuthExpired |
| 10 | 错误映射 | 401/429/500 分别映射到对应 Kind |
| 11 | 凭据隔离 | 接入型店铺不调用 shop_credential；代码适配器仍走原路径 |
| 12 | SSRF | 接入 base_url 为私网时 Fetch 失败，不发起连接 |
| 13 | 端到端 | 接入 → 端点(order) → 同步任务 → sync_run success → 订单落库 |
| 14 | 平台停用 | 删除接入后 platform.status=disabled，既有 shop 仍可查 |
| 15 | 租户隔离 | 其他租户的 `integration:<id>` 不可解析 |
| 16 | 全量 | `verify` 通过 |
| 17 | 平台认证类型 | 用 bearer 认证创建接入，平台行保存 `auth_type='bearer'` |
| 18 | 迁移往返 | 存在 bearer 平台行时成功执行 44 → 43 → 44，回滚时认证类型归一为 `api_key`，平台行 ID 保留 |

## 4. 不做

- 字段映射配置化（继续用现有 mapping profile）
- OAuth2（三期仍返回不支持）
- Webhook

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-038-integration-sync.md。

分支：feat/be-idn-038-integration-sync（从 ccbd805 开）

必读：本卡 §0 事实核对、docs/design/integration-design.md §6、
internal/modules/connector/（types/registry）、
internal/bootstrap/sync_runtime.go（syncFetch 156-196 行）、
internal/modules/sync/orchestrator.go、
internal/modules/integration/（service/endpoints/debug 的认证与出站实现）、
internal/kernel/netguard/

改动：
1. 迁移 000044：endpoint 增加 resource/items_path/external_id_path + 唯一索引
2. 接入创建/更新/删除时维护 platform 行
3. Registry 增加 Resolver 与 Resolve（Get 不变）
4. syncFetch 改用 Resolve；integration: 前缀跳过 shop_credential
5. integration 模块新增 SyncAdapter（分页/认证/错误映射）
6. 测试覆盖两页游标、offset、空页、重复游标、单次执行页数上限、错误映射、SSRF 和端到端落库

约束：
- 不改现有代码适配器（shopee/mock）行为
- 不缓存明文凭据
- 错误与日志不含查询值与请求头
- 不新增第三方依赖

验收按卡片 §3 逐条贴证据：
- 第 5、6 条贴两页请求的 URL（脱敏）与结果条数
- 第 8 条贴重复游标的终止状态与每次执行的请求数
- 第 13 条贴 sync_run 与订单表计数
完成后停下报告，不要做前端。
```
