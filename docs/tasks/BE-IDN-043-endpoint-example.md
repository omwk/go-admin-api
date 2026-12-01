# BE-IDN-043 · 端点参数示例字段与校验错误信息

- ID: BE-IDN-043
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.5 人日
- 分支: `feat/be-idn-043-endpoint-example`
- 依赖: BE-IDN-037（已合并）

---

## 0. 事实核对

```
1) 前端参数模型包含 example（apps/admin/src/views/integration/endpoints/endpoint-form-drawer.vue）
   每行参数提交 { name, in, required, type, example }

2) 后端 Parameter 结构没有 Example 字段（internal/modules/integration/types.go）
   type Parameter struct { Name, In string; Required bool; Type string }

3) 请求解码使用 DisallowUnknownFields（internal/modules/integration/http.go:242）
   → 多出的 example 字段直接 400

4) 实测（本机 18080）
   { in: "query", ... }                        → 201
   { in: "query", ..., "example": "json" }     → 400 请求参数无效
```

结论：**只要参数填了「示例」，端点就保存不了。** 这是前后端契约不一致。

## 1. 改动

### 1.1 Parameter 增加 example

```go
type Parameter struct {
    Name        string `json:"name"`
    In          string `json:"in"`
    Required    bool   `json:"required"`
    Type        string `json:"type"`
    Example     string `json:"example,omitempty"`
    Description string `json:"description,omitempty"` // ≤200，说明「这个参数是什么」
}
```

- 存库：参数以 JSONB 数组整体保存，加字段自动往返，无需迁移
- 读取：`ListEndpoints` / `GetEndpoint` 返回 example 与 description
- 长度限制：example ≤500，description ≤200
- OpenAPI 同步

### 1.2 空 body 模板归一化

现状：GET 请求带 `body_template: {}` 或 `""` → 400。

```go
// 归一化：null / "" / "{}" / "[]" 视为未提供
func normalizeTemplate(raw json.RawMessage) json.RawMessage
```

归一化后再做「GET 不支持 body 模板」的判断。理由：前端表单默认空对象是常见形态，
把它当成「用户填了 body」是误判。

### 1.3 校验错误信息具体化

现状所有失败都返回 `请求参数无效`（10001），无法定位。

改为带原因的 message（错误码仍 10001）：

| 场景 | message |
|---|---|
| path 参数无占位 | `参数 type 声明为 path，但路径 /api/x.php 中缺少 {type}` |
| body 参数无占位 | `参数 q 声明为 body，但 body 模板中缺少 {{q}}` |
| 参数名重复 | `参数名 type 重复` |
| 位置非法 | `参数 type 的位置必须是 path、query 或 body` |
| 类型非法 | `参数 type 的类型必须是 string、number、integer 或 boolean` |
| GET 带 body | `GET 请求不支持 body 模板` |
| 路径非法 | `路径必须以 / 开头且不能包含 ? # \` |
| 分页字段缺失 | `分页方式为 cursor 时必须填写 cursor_path` |

- 前端已有 `integrationErrorMessage` 直接展示 `message`，无需改前端
- 不泄露内部细节（不回显 body 内容）

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | example 保存 | 带 example 的参数 → 201，回读 example 一致 |
| 2 | 无 example | 不传 example 仍可保存 |
| 3 | 长度 | example 超 500 / description 超 200 → 400 且 message 指明 |
| 3.1 | 说明字段 | 带 description 保存 → 回读一致；不传则为空 |
| 4 | 空 body 模板 | GET + `body_template: {}` / `""` / `null` → 201 |
| 5 | 真实 body | GET + 非空模板 → 400「GET 请求不支持 body 模板」 |
| 6 | path 缺占位 | message 含参数名与路径 |
| 7 | 重复参数名 | message 含重复的名字 |
| 8 | 非法位置/类型 | message 指明允许值 |
| 9 | 分页字段 | cursor 缺 cursor_path → 400 且 message 指明 |
| 10 | 回归 | 原有合法请求全部仍 201 |
| 11 | 契约 | OpenAPI 双向一致 |
| 12 | **调试占位** | `GET /integrations/{id}/endpoints` 返回 example；调试抽屉参数输入框以它作为 placeholder（前端已实现，需真实接口验证） |
| 13 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-043-endpoint-example.md。

分支：feat/be-idn-043-endpoint-example（从最新 main 38b62e2 开）

必读：本卡 §0、internal/modules/integration/types.go（Parameter）、
endpoints.go（validateEndpoint）、http.go:235 decodeBody、sync_page.go（参数渲染）、
api/openapi/integration.yaml

改动：
1. Parameter 增加 Example（≤500），存库与回读
2. body_template 归一化：null/""/{}/[] 视为未提供
3. validateEndpoint 返回具体原因（错误码仍 10001）
4. OpenAPI 同步
5. 测试覆盖卡片 §2 十二条

约束：
- 不改变合法请求的行为
- 不回显请求体内容
- 不新增依赖

验收按卡片 §2 十三条逐条贴证据：
- 第 1 条贴保存与回读
- 第 6、7 条贴具体 message
- 第 12 条贴端点响应中的 example 与调试抽屉截图/说明
完成后停下报告，不要做前端。
```
