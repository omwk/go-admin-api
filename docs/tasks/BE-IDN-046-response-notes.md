# BE-IDN-046 · 端点响应字段说明

- ID: BE-IDN-046
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 0.5 人日
- 分支: `feat/be-idn-046-response-notes`
- 依赖: BE-IDN-037（端点表）

---

## 0. 事实核对

```
1) integration_endpoint 无任何「响应结构说明」字段
   （migrations/000043 建表时的列：code/name/method/path/parameters/
     body_template/response_sample/pagination_mode/cursor_path/offset_param/
     resource/items_path/external_id_path/status）
2) response_sample 是 json.RawMessage（原样存 jsonb），可任意层级
3) 参数已有 description（BE-IDN-043），但那是「请求侧」
```

结论：响应侧说明只差一个扁平 map，**不需要递归 schema**。

## 1. 设计

```sql
ALTER TABLE integration_endpoint
  ADD COLUMN response_notes jsonb NOT NULL DEFAULT '{}'::jsonb;
```

结构（扁平，键为路径字符串）：

```json
{
  "code": "状态码，200 表示成功",
  "msg": "错误信息",
  "title": "视频标题",
  "video": "视频直链，有时效",
  "images[].url": "图片地址"
}
```

- 键：**只做字符串匹配**，不解析多层结构；`[]` 表示数组元素
- 值：≤300 字符
- 键 ≤300 字符，最多 100 条
- 不强制键必须存在于 `response_sample`（样例可能被清空），
  但保存时若 sample 非空且键解析不到，**仅记警告日志**，不阻断

## 2. 改动

### 2.1 接口

- `POST/PUT /admin/integrations/{id}/endpoints` 增加 `response_notes`（可选，对象，值必须是字符串）
- 详情/列表返回 `response_notes`（列表可省略以控制体积，详情必须返回）
- 校验失败消息具体化：`响应说明的第 3 项路径不能超过 300 字符` / `响应说明最多 100 条`

### 2.2 存储

- 读写按 `map[string]string` 处理，按 key 排序后返回（稳定输出，便于 diff 与测试）
- 空对象按 `{}` 返回，不返回 null

### 2.3 OpenAPI

`response_notes: object<string,string>`，附示例。

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 保存 | 两条说明 → 201，回读一致 |
| 2 | 排序 | 返回按 key 升序，重复请求顺序稳定 |
| 3 | 空 | 不传或传 `{}` → 返回 `{}` |
| 4 | 长度 | 键/值超 300 → 400 且消息指第几项 |
| 5 | 数量 | 101 条 → 400 且消息指明上限 |
| 6 | 类型 | 值不是字符串 → 400 |
| 7 | 样例不匹配 | sample 非空且键解析不到 → 201，仅日志警告 |
| 8 | 更新清空 | 传 `{}` 覆盖 → 回读 `{}` |
| 9 | 契约 | OpenAPI 双向一致 |
| 10 | 全量 | `verify` 通过 |

## 4. 不做

- 递归 schema / 类型定义 / 必填标记
- 从 OpenAPI 自动生成说明
- 前端编辑器（在 FE-023 里做）

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-046-response-notes.md。

分支：feat/be-idn-046-response-notes（从最新 main 9126ed7 开）

必读：本卡 §0、internal/modules/integration/types.go（EndpointInput/Endpoint）、
endpoints.go、internal/bootstrap/integration_endpoint_store.go、
migrations/000043_integration_endpoint.up.sql

改动：
1. 迁移 000046：response_notes jsonb 默认 {}
2. 端点创建/更新/详情支持 response_notes（map[string]string）
3. 校验：键/值 ≤300、≤100 条、值为字符串，错误消息指明第几项
4. 返回按 key 升序；空对象返回 {}
5. sample 非空且键解析不到 → 仅警告日志
6. OpenAPI 更新

约束：
- 不改现有字段语义
- 不做递归结构

验收按卡片 §3 十条逐条贴证据：
- 第 2 条贴两次响应，证明顺序一致
- 第 7 条贴警告日志与 201
完成后停下报告，不要做前端。
```
