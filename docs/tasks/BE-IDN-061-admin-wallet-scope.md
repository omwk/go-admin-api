# BE-IDN-061 · 管理端钱包支持租户内代管

- ID: BE-IDN-061
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.3 人日
- 分支: `feat/be-idn-061-admin-wallet-scope`
- 依赖: BE-IDN-054 / 060（已合并）

---

## 0. 问题（实测）

```
GET  /admin/wallets                  → 返回租户内所有账户（AccountWallets）
POST /admin/wallets/{id}/recharge    → 只允许自己钱包（OwnedWallet）
GET  /admin/wallets/{id}/txns        → 同上
```

结果：管理员能看到用户 A 的钱包，却充不了值、看不了流水。

根因：

```go
// http.go:56
a := Actor{TenantID: user.TenantID, UserID: user.ID}

// credit.go Topup
before, err := s.store.OwnedWallet(tx, a, id)   // owner_user_id = actor
```

管理端接口已由 `billing:wallet:recharge` / `billing:wallet:list` 保护，
不应该再叠加「本人」限制；**本人限制只适用于用户前台**。

## 1. 改动

### 1.1 Actor 增加管理范围

```go
type Actor struct {
    TenantID, UserID int64
    AllWallets       bool   // 管理端：租户内全部账户
}
```

- 管理端 handler 构造 Actor 时 `AllWallets: true`（路由已权限守卫）
- 用户前台（portal）保持 `false`，只能本人

### 1.2 存储层

```
OwnedWallet(a, id):
  AllWallets  → WHERE tenant_id=? AND id=?
  否则        → 原 owner 条件

Txns(a, id):
  同上
```

- 租户隔离不变：跨租户 id 仍 404
- 审计 actor 仍是操作的管理员

### 1.3 不做

- 平台超管跨租户代管（当前路由按 claims 租户取数，保持）
- 前台放开任何管理范围

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 管理员充值他人钱包 | 200；余额增加；流水 topup，actor=管理员 |
| 2 | 管理员看他人流水 | 200，记录正确 |
| 3 | 非超管但具备权限 | 同样可代管租户内钱包 |
| 4 | 前台隔离 | portal 用户不能调用 /admin/wallets（403） |
| 5 | 跨租户 | 传其他租户 wallet id → 404 |
| 6 | 前台本人 | portal 充值/流水仍只能本人账户 |
| 7 | 契约 | OpenAPI 无需改；错误码不变 |
| 8 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-061-admin-wallet-scope.md。

分支：feat/be-idn-061-admin-wallet-scope（从最新 main 44c7b28 开）

必读：本卡、internal/modules/billing/types.go（Actor）、
internal/modules/billing/http.go（Actor 构造）、credit.go（Topup）、
internal/bootstrap/billing_store.go（ownedWalletQuery / OwnedWallet / Txns）、
portal 相关 wallet 调用（确认不受影响）

改动：
1. billing.Actor 增加 AllWallets
2. 管理端 handler 构造时置 true
3. OwnedWallet / Txns 在 AllWallets 时按 tenant+id 查询
4. 测试：管理员代管、非超管有权限、跨租户 404、portal 仍本人

约束：
- 不改变 portal 行为
- 不新增接口
- 租户隔离不变

验收按卡片 §2 八条逐条贴证据：
- 第 1 条贴充值前后的余额与流水的 actor_id
- 第 5 条贴跨租户 404
完成后停下报告，不要做前端。
```
