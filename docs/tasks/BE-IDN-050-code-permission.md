# BE-IDN-050 · 兑换码查看权限拆分

- ID: BE-IDN-050
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.2 人日
- 分支: `feat/be-idn-050-code-permission`
- 依赖: BE-IDN-049（已合并）

---

## 0. 问题

BE-IDN-049 把「查看兑换码」与「生成兑换码」都绑在 `billing:wallet:recharge` 上：

```
菜单「兑换码」       billing:wallet:recharge
GET /recharge-codes  billing:wallet:recharge
```

后果：**只有查看权限的运营/客服看不到兑换码记录**，必须给「能生成钱」的权限才能看列表。

这与最小权限原则冲突：查看元数据（不含码值）是低风险操作。

## 1. 改动

| 能力 | 权限 |
|---|---|
| 菜单「兑换码」 | `billing:wallet:list` |
| `GET /admin/recharge-codes` | `billing:wallet:list` |
| `POST /admin/recharge-codes`（生成） | `billing:wallet:recharge`（不变） |

- 钱包菜单/接口维持现状
- seed 投影与覆盖守卫同步
- OpenAPI 权限声明同步

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 仅 list 权限 | 菜单出现「兑换码」；GET 列表 200 |
| 2 | 仅 list 权限 | 生成兑换码 → 403 |
| 3 | 仅 recharge 权限 | 生成 **201**（现有契约，创建语义）；列表 403（未给 list） |
| 4 | 两者都有 | 全部可用 |
| 5 | 菜单投影 | 权限变化后 seed 更新菜单权限码 |
| 6 | 契约 | OpenAPI 与路由一致 |
| 7 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-050-code-permission.md。

分支：feat/be-idn-050-code-permission（从最新 main ded5efb 开）

必读：本卡、internal/modules/billing/http.go、
internal/modules/identity/seed_catalog.go（兑换码菜单）、
seed_expectations / seed_projection_test、api/openapi/billing.yaml

改动：
1. 兑换码菜单权限改为 billing:wallet:list
2. GET /admin/recharge-codes 权限改为 billing:wallet:list
3. POST /admin/recharge-codes 保持 billing:wallet:recharge
4. seed 投影与守卫、OpenAPI 同步

约束：
- 不改变生成/兑换语义
- 不返回码值

验收按卡片 §2 七条逐条贴证据：
- 第 1、2 条用「仅 list 权限」账号验证
- 第 3 条用「仅 recharge 权限」账号验证，生成状态码按 201 断言
完成后停下报告，不要做前端。
```
