# BE-IDN-054 · 账户钱包与 Key 消费限额

- ID: BE-IDN-054
- 类型: 重构
- 仓库: 后端
- 状态: 待实现
- 预计: 2 人日
- 分支: `feat/be-idn-054-account-wallet`
- 依赖: BE-IDN-053（可并行，文件不重叠）
- 依据: `docs/design/refactor-account-billing-portal.md` §2

---

## 0. 事实核对

```
1) wallet 当前按 app 建（migrations/000019_billing_wallet.up.sql）
   wallet(id, tenant_id, app_id, currency, balance_cents, frozen_cents, status)
   call_charge 记录 wallet_id + app_id
2) 计费查询按 wallet.id 操作（internal/bootstrap/billing_ledger.go:63/84）
3) api_client 无 account、无金额限额字段
4) 无「按 Key 的消费金额」统计表（现有 api_quota 是调用次数）
```

## 1. 目标模型

```
tenant
└ user (sys_user)
    └ billing_account (owner_user_id 唯一)
        ├ wallet (account_id 唯一)
        └ api_client[] (account_id, spend limits)
```

## 2. 改动

### 2.1 迁移 000048

```sql
CREATE TABLE billing_account (
  id bigserial PRIMARY KEY,
  tenant_id bigint NOT NULL REFERENCES tenant(id),
  owner_user_id bigint NOT NULL,
  name text NOT NULL,
  currency text NOT NULL DEFAULT 'CNY',
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','frozen')),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, owner_user_id)
);

ALTER TABLE wallet ADD COLUMN account_id bigint REFERENCES billing_account(id);
ALTER TABLE wallet ALTER COLUMN app_id TYPE text;          -- 允许历史钱包保留
ALTER TABLE api_client
  ADD COLUMN account_id bigint REFERENCES billing_account(id),
  ADD COLUMN spend_limit_daily_cents bigint NOT NULL DEFAULT 0,
  ADD COLUMN spend_limit_monthly_cents bigint NOT NULL DEFAULT 0;

CREATE TABLE client_spend (
  client_id bigint NOT NULL,
  tenant_id bigint NOT NULL,
  day date NOT NULL,
  spent_cents bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (client_id, day)
);
```

数据迁移（同一迁移内）：

1. 为每个 `api_client.owner_user_id` 建一个账户（名称 = 用户名）
2. 新建账户钱包，余额/冻结 = 该 owner 所有旧 app 钱包之和
3. 旧 app 钱包 `status='closed'` 保留（流水仍可查）
4. `api_client.account_id` 回填
5. `wallet.account_id` 唯一索引（`WHERE account_id IS NOT NULL`）

### 2.2 计费流程

`Charge` 解析钱包改为：

```
app_id → api_client.account_id → wallet.account_id
```

平台账户未创建时惰性创建（同一事务，唯一约束兜底）。

**Key 限额检查**（冻结前）：

```sql
-- 日
SELECT coalesce(sum(spent_cents),0) FROM client_spend
WHERE client_id=? AND day=CURRENT_DATE
-- 月
SELECT coalesce(sum(spent_cents),0) FROM client_spend
WHERE client_id=? AND day >= date_trunc('month', CURRENT_DATE)
```

- `limit = 0` 表示不限
- `已花 + 本次预估 > limit` → `429` / `80204`「Key 已达消费上限」
- 结算时 `client_spend` 按实际金额 upsert 累加（同一事务）

### 2.3 管理端接口

```
GET  /admin/wallets
  → [{ id, account_id, owner_user_id, owner_name, app_id(null),
       balance_cents, frozen_cents, status, updated_at }]

POST /admin/wallets { owner_user_id }     -- 开通账户（已有则返回）
POST /admin/wallets/{id}/recharge         -- 按账户钱包充值（不变）

GET /admin/api-clients
  + account_id, spend_limit_daily_cents, spend_limit_monthly_cents
PUT /admin/api-clients/{id}
  + spend_limit_daily_cents, spend_limit_monthly_cents
```

- 兑换码充入账户钱包
- 旧 `POST /wallets { app_id }` 移除（或保留 410 提示迁移）——**直接移除**，项目未上线

### 2.4 对账与账单

- `wallet_txn` 继续带 `app_id`（消费归属）
- 对账查询 `wallet.app_id` 改为 `owner user` 维度
- 账单按账户出；明细按 app 汇总

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 账户自动建 | 用户首次访问/建 Key 时账户与钱包存在，余额 0 |
| 2 | 共享余额 | 同一用户 2 个 Key → 同一 wallet；A 消费后 B 可用余额同步减少 |
| 3 | 一次充值 | 充值 10 元 → 两个 Key 都可用 |
| 4 | 日限额 | Key 限额 1 元，消费 1 元后再调 → 429/80204 |
| 5 | 月限额 | 跨日累计到月限额后拒绝；次日不满日限额仍可调 |
| 6 | 限额为 0 | 不限制 |
| 7 | 结算入账 | settle 后 client_spend 当日金额增加 |
| 8 | 用户隔离 | 用户 A 的钱包/Key 对用户 B 不可见 |
| 9 | 迁移 | 旧 app 钱包余额合并到 owner 账户；旧钱包 closed |
| 10 | 对账 | 迁移后账户余额 = 流水汇总 |
| 11 | 契约 | OpenAPI 更新 |
| 12 | 全量 | `verify` 通过 |

## 4. 不做

- 多用户共享账户（预留 owner_user_id，后续加成员表）
- 在线支付
- 前台页面（P2/P3）

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-054-account-wallet.md。

分支：feat/be-idn-054-account-wallet（从最新 main 起）

必读：本卡 §0、docs/design/refactor-account-billing-portal.md §2、
migrations/000019_billing_wallet.up.sql、
internal/modules/billing/（charge.go / credit.go / http.go）、
internal/bootstrap/billing_ledger.go（实际账本实现）、
internal/bootstrap/（billing_*.go、gateway_* 中 wallet 查询）、
api/openapi/billing.yaml

改动：
1. 迁移 000048：billing_account、wallet.account_id、api_client 限额与 account_id、
   client_spend；旧钱包合并迁移
2. Charge 按 account 取钱包；限额检查（日/月）；结算写 client_spend
3. 管理端钱包列表/开通按 owner；充值不变
4. api_client 增加限额字段（创建/更新/列表）
5. 对账与账单查询改为账户维度
6. OpenAPI 更新

约束：
- 旧 wallet_txn 不动
- 旧钱包 closed 保留
- 不新增依赖

验收按卡片 §3 十二条逐条贴证据：
- 第 2、3 条贴两个 Key 共享余额的前后 SQL
- 第 4、5 条贴 80204 与实际花费
完成后停下报告，不要做前端。
```
