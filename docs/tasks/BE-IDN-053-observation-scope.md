# BE-IDN-053 · 调用日志与用量按客户端归属隔离

- ID: BE-IDN-053
- 类型: 修复（安全）
- 仓库: 后端
- 状态: 待实现
- 预计: 0.5 人日
- 分支: `feat/be-idn-053-observation-scope`
- 依赖: BE-IDN-029（观测接口）
- 依据: `docs/design/refactor-account-billing-portal.md` §4

---

## 0. 问题（已复现）

普通用户（销售角色 + 开放平台权限）在「调用日志」「用量统计」中能看到 admin 名下客户端的调用记录。

代码事实：

```
bootstrap/gateway_observation_store.go:31 observationQuery
  if !scope.CrossTenant {
      q.Where("l.tenant_id=?", scope.TenantID)    ← 只过滤租户
  }

bootstrap/gateway_routes.go ListClients
  Where("c.tenant_id=? AND c.owner_user_id=?", ...)   ← 按 owner
```

**客户端列表按 owner 隔离，调用日志/统计/试调目标没有**，同租户任何拥有 `gateway:call:read` 的用户都能读全租户调用。

| 入口 | 现状 |
|---|---|
| `GET /admin/api-calls` | 仅租户 |
| `GET /admin/api-calls/summary` | 仅租户 |
| `POST /admin/api-clients/{id}/try` | `ObservationClient` 仅租户 |

## 1. 改动

### 1.1 观测作用域

```go
type ObservationScope struct {
    Actor
    CrossTenant bool   // 平台超管
    AllClients  bool   // 租户超管
}
```

构造处（`observation_http.go`）：

- `CrossTenant = user.IsSuper && user.TenantID == platformID`
- `AllClients = user.IsSuper`

### 1.2 查询追加归属条件

`observationQuery`（`ListCalls` 与 `SummarizeCalls` 共用）：

```sql
-- 非 AllClients 时
l.client_id IN (
  SELECT id FROM api_client
  WHERE tenant_id = ? AND owner_user_id = ?
)
```

- `CallFilter.ClientID` 指向他人客户端 → 返回空结果，不泄露存在性
- 统计的 `total` 与明细使用同一函数，口径一致

### 1.3 试调目标

`ObservationClient`：

```sql
WHERE c.id=? AND c.tenant_id=?
  AND (AllClients OR c.owner_user_id=actor)
```

- 他人客户端 → 404（`ResourceUnavailable`）
- 超管不受影响

### 1.4 不做

- 按部门的数据范围（另开卡）
- 不新增权限码
- 不改前端

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 普通用户日志 | 只返回自己 client 的调用；他人记录 0 条 |
| 2 | 他人 client_id | 查询返回空列表，不是 403/404 泄露存在性 |
| 3 | 统计口径 | summary 的 total 与自己日志条数一致 |
| 4 | 分组统计 | 按 client/route/day 聚合只含自己的调用 |
| 5 | 试调他人 | 404 |
| 6 | 租户超管 | 看到本租户全部客户端调用 |
| 7 | 平台超管 | 跨租户可见（现状不变） |
| 8 | 跨租户 | 普通用户仍看不到其他租户 |
| 9 | 回归 | admin 现有观测数据不变 |
| 10 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-053-observation-scope.md。

分支：feat/be-idn-053-observation-scope（从最新 main 起）

必读：本卡 §0、docs/design/refactor-account-billing-portal.md §4、
internal/modules/gateway/observation_types.go、observation_http.go、
try.go、internal/bootstrap/gateway_observation_store.go、
internal/bootstrap/gateway_routes.go（ListClients 的 owner 条件）

改动：
1. ObservationScope 增加 AllClients；构造处 IsSuper 时置 true
2. observationQuery 非 AllClients 时追加客户端归属子查询
   （ListCalls 与 SummarizeCalls 共用）
3. ObservationClient 增加 owner 条件（除非 AllClients）
4. 测试：两个普通用户互不可见、超管全租户、跨租户隔离、试调他人 404

约束：
- 不改变超管行为
- 不新增权限码
- 传他人 client_id 返回空列表（不泄露存在性）

验收按卡片 §2 十条逐条贴证据：
- 第 1、2 条用两个普通账号交叉验证
- 第 5 条贴 404
完成后停下报告，不要做前端。
```
