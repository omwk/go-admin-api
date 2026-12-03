# BE-IDN-049 · 计费菜单与兑换码列表

- ID: BE-IDN-049
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 0.5 人日
- 分支: `feat/be-idn-049-billing-menus`
- 依赖: 无（计费后端已实现）

---

## 0. 事实核对

```
1) 计费后端接口（billing/http.go）
   GET  /admin/wallets
   GET  /admin/wallets/:id  /wallets/:id/txns
   POST /admin/wallets               { app_id }
   POST /admin/wallets/:id/recharge  { amount_cents, note }
   POST /admin/recharge-codes        { amount_cents, count, expires_at }
   权限：billing:wallet:list / billing:wallet:recharge

2) 菜单
   seed_catalog.go 中无 billing/计费 菜单 → 前端无法进入

3) 兑换码只能生成、不能查询
   Mint 返回明文（仅一次）；recharge_code 表存 hash，
   → 缺 GET 列表接口，管理员无法看到已生成/已使用的码
```

## 1. 改动

### 1.1 菜单

```
计费管理 (dir, /billing, sort 7)
├ 钱包    /billing/wallets  billing/wallets/index  billing:wallet:list      sort 1
└ 兑换码  /billing/codes    billing/codes/index    billing:wallet:recharge  sort 2
```

- 写入 seed_pages 覆盖守卫
- 权限码已存在，无需新增

### 1.2 兑换码列表

| 方法 | 路径 | 权限 |
|---|---|---|
| GET | `/api/v1/admin/recharge-codes` | `billing:wallet:recharge` |

```
GET /admin/recharge-codes?status=unused|used|expired&page=&page_size=
→ { list: [{ id, amount_cents, currency, status, created_at,
             expires_at, used_at, used_by_app_id }], total, page, page_size }
```

- **不返回码值**（只有 hash；明文仅在生成时返回一次）
- 支持按状态过滤；默认全部
- 租户隔离
- 排序：`created_at desc`

### 1.3 OpenAPI

补充列表接口与菜单说明。

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 菜单可见 | 超管 `/auth/menus` 含「计费管理」与两页 |
| 2 | 权限过滤 | 无 `billing:wallet:list` 不看钱包；无 `billing:wallet:recharge` 不看兑换码 |
| 3 | 覆盖守卫 | 删除任一菜单 → 测试失败 |
| 4 | 兑换码列表 | 生成 3 个后可列出 3 条，状态 unused |
| 5 | 不返回码值 | 响应中无 32+ 字符的码字符串 |
| 6 | 状态过滤 | 使用一个后按 used 过滤命中，unused 不含它 |
| 7 | 租户隔离 | 其他租户不可见 |
| 8 | 契约 | OpenAPI 双向一致 |
| 9 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-049-billing-menus.md。

分支：feat/be-idn-049-billing-menus（从最新 main 101de85 开）

必读：本卡 §0、internal/modules/billing/http.go、
internal/modules/billing/credit.go（Mint/Code）、
internal/modules/identity/seed_catalog.go、seed_pages_test.go

改动：
1. 新增「计费管理」目录与钱包/兑换码两页菜单（简写 component）
2. GET /admin/recharge-codes（状态过滤、分页、不返回码值）
3. OpenAPI 更新

约束：
- 不返回码明文
- 不改现有充值/生成语义

验收按卡片 §2 九条逐条贴证据：
- 第 5 条贴响应字段清单，证明无码值
完成后停下报告，不要做前端。
```
