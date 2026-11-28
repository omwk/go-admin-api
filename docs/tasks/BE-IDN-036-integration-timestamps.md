# BE-IDN-036 · 接入定义时间戳返回零值

- ID: BE-IDN-036
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.1 人日
- 分支: `feat/be-idn-036-integration-timestamps`
- 依赖: BE-IDN-035（已合并）

---

## 0. 事实核对

```
1) 数据库有值
   select id, created_at, updated_at from integration;
   → 1 | 2026-11-28 22:17:11.503959+00 | 2026-11-28 22:17:17.390529+00

2) 接口返回零值
   GET /admin/integrations/1
   → "created_at":"0001-01-01T00:00:00Z","updated_at":"0001-01-01T00:00:00Z"
   （创建与详情的响应都一样）

3) 转换函数丢弃字段
   internal/bootstrap/integration_store.go
   func integrationDefinition(row integrationRow) integration.Definition {
       return integration.Definition{ ... Status: row.Status, CreatedBy: row.CreatedBy}
   }
   → 未复制 CreatedAt / UpdatedAt
```

## 1. 改动

`integrationDefinition` 补两个字段：

```go
return integration.Definition{ ..., CreatedBy: row.CreatedBy,
    CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
```

同时检查：

- 列表 `ListView` 与详情 `DetailView` 都从 `Definition` 取值（已有），无需改
- `Update` 与 `SetCredentials` 后返回的记录也应带最新 `updated_at`
  （确认这两条路径是回读数据库而不是拼装）

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 创建 | 响应 `created_at` 非零且与数据库一致（±1s） |
| 2 | 详情 | `created_at`、`updated_at` 与数据库一致 |
| 3 | 列表 | 每行时间非零 |
| 4 | 更新 | `updated_at` 大于 `created_at`，且与数据库一致 |
| 5 | 凭据单独更新 | 同上 |
| 6 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-036-integration-timestamps.md。

分支：feat/be-idn-036-integration-timestamps（从最新 main 1a20070 开）

必读：本卡 §0、internal/bootstrap/integration_store.go（integrationDefinition）、
internal/modules/integration/types.go

改动：
1. integrationDefinition 补 CreatedAt / UpdatedAt
2. 核对 update 与 credentials 更新路径返回的记录是回读数据库
3. 加断言测试：创建与更新后的时间戳与数据库一致

约束：
- 不改接口形状
- 不改表结构

验收按卡片 §2 六条逐条贴证据：
- 第 1、2 条贴响应 JSON 与 SQL 查询对照
完成后停下报告，不要做前端。
```
