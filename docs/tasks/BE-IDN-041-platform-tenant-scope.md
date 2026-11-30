# BE-IDN-041 · 平台目录按租户过滤接入平台

- ID: BE-IDN-041
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.3 人日
- 分支: `feat/be-idn-041-platform-tenant-scope`
- 依赖: BE-IDN-038（已合并）

---

## 0. 事实核对

```
1) 平台目录查询（bootstrap/shop_scope.go:122）
   q.Select("id, code, name, auth_type, capabilities, config_schema, status").
     Order("id asc").Find(&rows)
   → 无任何租户条件，返回全表

2) 平台表无 tenant_id 列
   information_schema: platform(id, code, name, auth_type, capabilities, config_schema, status)

3) 接入平台行的 code 形如 integration:<id>
   由 BE-IDN-038 自动创建，name = 接入名称

4) 影响
   租户 A 打开「新建店铺」的平台下拉，会看到租户 B 的接入名称
   （名称可能含内部系统名、项目代号）
```

## 1. 改动

`Platforms(ctx)` 加过滤：

```sql
WHERE code NOT LIKE 'integration:%'
   OR code IN (
        SELECT 'integration:' || id FROM integration
        WHERE tenant_id = ? AND status <> 'deleted'
      )
```

- 全局平台（shopee/taobao/shopify）对所有租户可见
- 接入平台只对本租户可见
- 已软删的接入不再出现在目录里（但仍保留 platform 行供历史店铺引用）

实现要点：

- 用当前 actor 的租户（`identity.ActorFromContext` 或现有 scope 机制），不要新增参数
- 使用 `EXISTS` 子查询而不是 `IN` 大列表（接入数量可能上百）
- 保持 `Order("id asc")` 与字段不变，前端无感

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 全局可见 | 租户 A 能看到 shopee/taobao/shopify |
| 2 | 本租户接入 | 租户 A 能看到自己的 `integration:<id>` |
| 3 | 跨租户不可见 | 租户 A 看不到租户 B 的接入平台（名称不泄露） |
| 4 | 软删隐藏 | 删除接入后，其平台行不再出现在目录 |
| 5 | 店铺创建不受影响 | 用本租户接入平台创建店铺成功 |
| 6 | 历史店铺可查 | 平台被禁用/接入被删后，既有店铺列表仍显示平台名 |
| 7 | 全量 | `verify` 通过 |

## 3. 不做

- 给 platform 表加 tenant_id（改动大，且全局平台需要 NULL 语义）
- 平台管理 CRUD

## 4. Codex prompt

```
实现 docs/tasks/BE-IDN-041-platform-tenant-scope.md。

分支：feat/be-idn-041-platform-tenant-scope（从最新 main 32f810a 开）

必读：本卡 §0、internal/bootstrap/shop_scope.go（Platforms，122 行）、
internal/modules/integration/（platform 行维护逻辑）、
现有 scope/actor 注入方式

改动：
1. Platforms 查询增加租户过滤：
   code NOT LIKE 'integration:%' OR EXISTS(本租户未删除接入)
2. 保持返回结构与排序不变
3. 集成测试：两租户各自建接入，互相不可见；全局平台都可见

约束：
- 不改表结构
- 不改前端契约
- 不缓存该查询

验收按卡片 §2 七条逐条贴证据：
- 第 3 条贴两租户的目录响应（证明互不可见）
完成后停下报告，不要做前端。
```
