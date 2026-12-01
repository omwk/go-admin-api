# BE-IDN-042 · 标准电商 JSON：自动建任务与映射模板

- ID: BE-IDN-042
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 2 人日
- 分支: `feat/be-idn-042-standard-sync`
- 依赖: BE-IDN-038 / 041（已合并，迁移 44）
- 依据：路线 B（先做开箱即用的窄路径）

---

## 0. 事实核对

```
1) 无创建同步任务的接口（sync/http.go:22-39）
   GET /sync-jobs、GET /sync-jobs/:id、POST /sync-jobs/:id/run
   → 没有 POST /sync-jobs，也没有修改 enabled 的接口

2) 调度只取 enabled=true（bootstrap/schedule_query.go:27）
   WHERE enabled = true AND credential_blocked_id IS NULL

3) 映射解析（bootstrap/sync_engine.go:184）
   mapping_version v JOIN mapping_profile p ON p.id=v.profile_id
   WHERE p.platform_id=? AND p.resource_type=? AND v.id=<active>
   → 映射按「租户 + 平台 + 资源」绑定，与店铺无关

4) mapping spec 结构（ingestion.Spec）
   {schema_version, resource, key_field, fields[{target,source}],
    collections[{target,source,key_field,fields[]}], status_tables}

5) 订单规范字段（order_sync_helpers_test.go:95-101）
   顶层：external_order_id、order_no、lifecycle_status、fulfillment_status、
         payment_status、currency、total_amount_cents、paid_amount_cents、
         goods_amount_cents、shipping_fee_cents、discount_cents、items_complete…
   明细：items 集合，key=external_item_id，含 title/currency/price_cents/qty/amount_cents
```

## 1. 标准结构（本次唯一的映射入口）

外部 API 只要返回这个结构，就能同步订单：

```json
{
  "data": [
    {
      "external_order_id": "A-1001",
      "order_no": "SO-1001",
      "lifecycle_status": "paid",
      "fulfillment_status": "unshipped",
      "payment_status": "paid",
      "after_sales_status": "none",
      "cancel_status": "none",
      "platform_status": "PAID",
      "currency": "CNY",
      "goods_amount_cents": 12000,
      "shipping_fee_cents": 900,
      "discount_cents": 0,
      "total_amount_cents": 12900,
      "paid_amount_cents": 12900,
      "refunded_amount_cents": 0,
      "payment_settled": false,
      "placed_at": "2026-12-01T10:00:00Z",
      "items_complete": true,
      "items_has_more": false,
      "items_expected_count": 1,
      "items_empty_confirmed": false,
      "allocation_source": "platform",
      "items": [
        {
          "external_item_id": "SKU-1",
          "title": "示例商品",
          "currency": "CNY",
          "price_cents": 6000,
          "qty": 2,
          "discount_cents": 0,
          "amount_cents": 12000,
          "order_discount_cents": 0,
          "refund_status": "none"
        }
      ]
    }
  ],
  "next": null
}
```

要求（**上游必须显式提供，不做推导或默认值**）：

| 字段 | 说明 |
|---|---|
| 五个状态 | `lifecycle_status` / `fulfillment_status` / `payment_status` / `after_sales_status` / `cancel_status`，取值必须在 `order/status.go` 的图内（如 fulfillment 用 `unshipped`，不是 `unfulfilled`） |
| 六个金额 | goods / shipping / discount / total / paid / **refunded**，单位分 |
| 结算 | `payment_settled` 布尔 |
| 明细结构 | `items_complete=true`、`items_has_more=false`、`items_expected_count` **等于 items 长度**、`allocation_source` 固定 `platform` |
| 明细金额 | 每项必须含 price / qty / **discount** / amount，且 `amount = price × qty − discount` |
| 明细币种 | 每项 `currency` 必须与订单 `currency` 相同 |
| 订单折扣分摊 | `allocation_source="platform"` 时**每项必须提供** `order_discount_cents`，且合计等于订单 `discount_cents` |
| 明细售后 | 每项 `refund_status` 必须是合法售后状态（如 `none`），否则 `invalid_item_refund` |

- 字段名就是规范名，映射只是 `$.<name>`，**不需要用户理解 JSONPath**
- 金额单位：**分**（与系统一致）
- `next` 为空 → 分页结束

> 为什么不做推导：`payment_settled`、`refunded_amount_cents`、`discount_cents`
> 是业务事实，系统不知道就是不知道；推导或填默认值会把「不确定」写成「确定」。
> `items_expected_count` 看似可算，但要求上游显式给出能暴露「分页截断导致明细不完整」，
> 这正是同步系统需要发现的问题。

## 2. 改动

### 2.1 建店铺时自动建任务

在店铺创建成功后（同事务）：

```
仅当 platform.code 以 "integration:" 开头
且该接入有 resource=order 的启用端点
  → 插入一条 sync_job：
      resource_type = 'order'
      cron = '*/30 * * * *'
      enabled = false          -- 默认暂停，避免建店即对外调用
      options = '{"page_size":50}'
```

- 幂等：已存在同 (shop, resource) 任务则跳过
- 不建 product/inventory 任务（本期没有模板）

### 2.2 映射模板自动创建

同样在店铺创建时（或接入启用 order 端点时），确保存在：

```
mapping_profile (tenant_id, platform_id, resource_type='order', status='active')
mapping_version (status='published', spec=标准模板, checksum=编译结果)
profile.active_version_id = version.id
```

- 模板 spec 见 §1 对应规则：`fields` 全部 `$.<target>`，`collections` 为 `$.items`
- 已存在则跳过（不覆盖租户后续修改）
- 模板写在 Go 常量里（`internal/bootstrap/standard_mapping.go`），不落文件

### 2.3 任务启停接口

```
PUT /sync-jobs/{id}
  { "enabled": true|false, "cron": "*/30 * * * *", "options": {...} }
  → 200 任务详情
```

- 权限 `sync:job:run`（复用）或新增 `sync:job:manage`（**优先复用，避免再动权限投影**）
- `enabled` 必填；`cron` 与 `options` 可选，缺省不变
- cron 用 5 段标准格式，非法 → 400
- 跨租户 → 404
- 审计 `sync.job.update`（**先登记 audit-events.md**）

| 接口 | 权限 | 请求 | 成功 |
|---|---|---|---|
| `PUT /api/v1/admin/sync-jobs/{id}` | `sync:job:run` | `enabled` 必填，`cron` / `options` 可选 | 200，任务详情 |

### 2.4 手动运行

- `POST /sync-jobs/{id}/run` 对 `enabled=false` 的任务**仍然可用**（手动触发不等于调度）
- 若该平台资源没有可用映射 → 返回 409，消息「该平台缺少 order 映射配置」

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 自动建任务 | 接入店铺创建后，sync_job 一条 order 任务，enabled=false |
| 2 | 幂等 | 重复触发（或重建店铺逻辑）不产生第二条 |
| 3 | 非接入平台 | 建 shopee 店铺不自动建任务（本期只覆盖接入） |
| 4 | 映射模板 | mapping_profile + published version 存在，active_version_id 指向它 |
| 5 | 不覆盖 | 已存在映射时不改写 |
| 6 | 启停接口 | PUT enabled=true → 200；调度查询能取到 |
| 7 | cron 校验 | 非法 cron → 400 |
| 8 | 手动运行 | enabled=false 时 POST run 仍可执行 |
| 9 | 无映射 | 缺映射时 run 返回 409 与明确消息 |
| 10 | 端到端 | 标准 JSON 上游 → 订单落库，金额/明细正确 |
| 11 | 审计 | `sync.job.update` 已登记且写入 |
| 12 | 租户隔离 | 跨租户 PUT/run → 404 |
| 13 | 契约 | OpenAPI 更新 |
| 14 | 全量 | `verify` 通过 |

## 4. 不做

- 映射规则可视化编辑（路线 A）
- product / inventory 模板
- 建店即启用调度

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-042-standard-sync.md。

分支：feat/be-idn-042-standard-sync（从最新 main 50bf19d 开）

必读：本卡 §0、internal/bootstrap/sync_engine.go（映射解析 184 行）、
internal/bootstrap/schedule_query.go、internal/modules/sync/http.go、
internal/modules/ingestion（Spec/Compile）、
internal/modules/shop/service.go（Create 事务）、
internal/bootstrap/order_sync_helpers_test.go（标准字段来源）、
docs/design/audit-events.md

改动：
1. 标准映射模板常量 + 建店时创建 profile/version/active
2. 接入店铺建店时自动建 order 任务（enabled=false，cron 每 30 分钟）
3. PUT /sync-jobs/{id}（enabled/cron/options），审计 sync.job.update
4. 手动 run 对 disabled 任务可用；缺映射返回 409
5. OpenAPI 更新

约束：
- 只处理 integration: 平台与 order 资源
- 不覆盖已有映射
- 不在建店时启用同步（防意外对外调用）

验收按卡片 §3 十四条逐条贴证据：
- 第 10 条贴上游标准 JSON、sync_run、sales_order 与 sales_order_item 行
- 第 9 条贴 409 消息
完成后停下报告，不要做前端。
```
