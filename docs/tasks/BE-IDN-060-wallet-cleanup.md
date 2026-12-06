# BE-IDN-060 · 清理钱包遗留模型

- ID: BE-IDN-060
- 类型: 重构（清理）
- 仓库: 后端
- 状态: 待实现
- 预计: 0.5 人日
- 分支: `feat/be-idn-060-wallet-cleanup`
- 依赖: BE-IDN-054（已合并）
- 依据：初期项目，旧数据无意义，不做兼容

---

## 0. 现状

054 把钱包改为「账户维度」，但保留了旧结构：

```
wallet.app_id        可空，旧 app 钱包标记 closed
wallet 仍允许 account_id 为空
closed 钱包 2 个（开发库）
billingStore.Wallet(ctx, tenant, appID) 仍按 app 查
billing_compensation.go 仍走 app 维度
```

这些兼容层已经没有意义。

## 1. 改动

### 1.1 迁移 000049

```sql
-- 旧钱包与其流水直接删除（数据无价值）
DELETE FROM wallet_txn WHERE wallet_id IN (SELECT id FROM wallet WHERE status='closed');
DELETE FROM wallet WHERE status='closed' OR account_id IS NULL;

ALTER TABLE wallet DROP COLUMN app_id;
ALTER TABLE wallet ALTER COLUMN account_id SET NOT NULL;
ALTER TABLE wallet ADD CONSTRAINT wallet_account_unique UNIQUE (account_id);
```

- 消费归属保留在 `call_charge.app_id` / `unit_txn.app_id`；`wallet_txn` 通过 `call_id` 关联，**不新增 `wallet_txn.app_id`**
- 若存在 account 钱包以外的数据，迁移直接失败（不静默丢账）

### 1.2 代码清理

- `Wallet` 结构删除 `AppID` 字段与 `status='closed'` 分支
- `billingStore.Wallet(ctx, tenant, appID)` → `WalletByAccount(ctx, tenant, accountID)`
- `billing_compensation.go` 按账户取钱包
- 对账/账单删除 `w.app_id` 引用
- 所有测试更新为账户维度；删除「旧钱包并存」「closed」相关用例
- OpenAPI：wallet 不再有 `app_id` 与 `closed` 状态说明

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 表结构 | wallet 无 app_id；account_id NOT NULL 且唯一 |
| 2 | 旧数据 | closed 钱包与其流水为 0 |
| 3 | 计费 | 充值、冻结、结算、退款正常 |
| 4 | 补偿 | 按账户补偿正确 |
| 5 | 对账 | 账户余额 = 流水汇总，无差异 |
| 6 | API | GET /admin/wallets 无 app_id 字段 |
| 7 | 测试 | 删除的兼容用例不再存在；全量通过；wallet_txn 无 app_id |
| 8 | 迁移 | up/down 可逆到 0 再 up |
| 9 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-060-wallet-cleanup.md。

分支：feat/be-idn-060-wallet-cleanup（从最新 main 起）

必读：本卡、migrations/000048_account_wallet.up.sql、
internal/modules/billing/（types.go / credit.go / charge.go）、
internal/bootstrap/（billing_store.go、billing_ledger.go、billing_compensation.go、
billing_reconcile_*.go、billing_statement_*.go）、api/openapi/billing.yaml

改动：
1. 迁移 000049：删除 closed/无账户钱包与其流水；删除 wallet.app_id；
   account_id NOT NULL + UNIQUE
2. 删除 Wallet.AppID、closed 分支
3. Wallet 查询改账户维度；补偿改账户
4. 对账/账单/OpenAPI 去掉 app_id 引用
5. 测试更新为账户维度，删除旧兼容用例

约束：
- 消费归属保留在 call_charge.app_id / unit_txn.app_id，wallet_txn 不加列
- 不做数据兼容；发现异常数据时迁移失败而非静默删除
- 旧迁移文件不改

验收按卡片 §2 九条逐条贴证据：
- 第 1、2 条贴表结构与行数
- 第 5 条贴对账无差异
完成后停下报告，不要做前端。
```
