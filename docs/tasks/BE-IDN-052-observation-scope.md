# BE-IDN-052 · 调用日志与用量按客户端归属隔离

- ID: BE-IDN-052
- 类型: 修复（安全问题）
- 仓库: 后端
- 状态: 待实现
- 预计: 0.5 人日
- 分支: `feat/be-idn-052-observation-scope`
- 依赖: BE-IDN-029（观测接口）

---

## 0. 问题（已复现）

普通用户（销售角色 + 开放平台权限）在「调用日志」「用量统计」中
**能看到 admin 名下客户端的调用记录**。

根因（代码事实）：

```
bootstrap/gateway_observation_store.go:31 observationQuery
  if !scope.CrossTenant {
      q.Where("l.tenant_id=?", scope.TenantID)   ← 只过滤租户
  }
  → 没有 owner 条件

bootstrap/gateway_routes.go ListClients
  Where("c.tenant_id=? AND c.owner_user_id=?", ...)   ← 客户端列表是按 owner 的
```

**客户端列表按 owner 隔离，但调用日志、统计、试调目标没有**——
任何拥有 `gateway:call:read` 的用户都能看到整个租户的调用。

同类问题：

| 入口 | 现状 |
|---|---|
| `GET /admin/api-calls` | 仅租户 |
| `GET /admin/api-calls/summary` | 仅租户 |
| `POST /admin/api-clients/{id}/try` | `ObservationClient` 仅租户 → 可试调他人客户端 |

## 1. 改动

### 1.1 观测作用域增加「可见全部客户端」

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

### 1.2 查询加 owner 条件

`observationQuery`：

```sql
-- 非 AllClients 时追加
l.client_id IN (
  SELECT id FROM api_client
  WHERE tenant_id = ? AND owner_user_id = ?
)
```

- `ListCalls` 与 `SummarizeCalls` 共用该函数 → 两处同时生效
- `CallFilter.ClientID` 指定的客户端若不属于当前用户 → 返回空（不泄露存在性）

### 1.3 试调目标

`ObservationClient`：

```sql
WHERE c.id=? AND c.tenant_id=?
  AND (AllClients OR c.owner_user_id=actor)
```

- 他人客户端 → 404（现有 `ResourceUnavailable`）

### 1.4 不做

- 不做按部门的数据范围（dept 维度的 scope guard 另开卡）
- 不改变超管行为

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 普通用户日志 | 只返回自己 client 的调用；他人记录 0 条 |
| 2 | 客户端过滤 | 传他人 client_id → 空列表，不是 403/泄露存在性 |
| 3 | 统计 | summary 的 total 与自己的日志条数一致 |
| 4 | 路由分组统计 | 按 route/day 聚合也只含自己的调用 |
| 5 | 试调 | 试调他人客户端 → 404 |
| 6 | 租户超管 | 看到本租户全部客户端调用 |
| 7 | 平台超管 | 跨租户可见（现有能力不变） |
| 8 | 跨租户 | 普通用户仍看不到其他租户 |
| 9 | 回归 | admin 现有观测页面数据不变 |
| 10 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-052-observation-scope.md。

分支：feat/be-idn-052-observation-scope（从最新 main 3080d8a 开）

必读：本卡 §0、internal/modules/gateway/observation_types.go、
internal/modules/gateway/observation_http.go（scope 构造）、
internal/modules/gateway/try.go、
internal/bootstrap/gateway_observation_store.go（observationQuery / ObservationClient）、
internal/bootstrap/gateway_routes.go（ListClients 的 owner 条件）

改动：
1. ObservationScope 增加 AllClients；构造处按 user.IsSuper 设置
2. observationQuery 非 AllClients 时追加 client owner 子查询
   （ListCalls 与 SummarizeCalls 共用）
3. ObservationClient 增加 owner 条件（除非 AllClients）
4. 测试：两个普通用户互相不可见、超管可见全租户、跨租户仍隔离、试调他人 404

约束：
- 不改变超管行为
- 不新增权限码
- 不泄露「客户端是否存在」

验收按卡片 §2 十条逐条贴证据：
- 第 1、2 条用两个普通账号交叉验证
- 第 5 条贴 404
完成后停下报告，不要做前端。
```
