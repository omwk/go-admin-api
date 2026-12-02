# BE-IDN-045 · 接入接口契约完善：未知字段提示与响应字段说明

- ID: BE-IDN-045
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.7 人日\n- 说明: **吸收原 BE-IDN-046（响应字段说明）**，同属接入模块契约，一次改完
- 分支: `feat/be-idn-045-unknown-field`
- 依赖: 无

---

## 0. 事实核对

```
internal/modules/integration/http.go:235 decodeBody
  decoder.DisallowUnknownFields()
  if decode 失败 → Fail(c, invalid()) → 10001「请求参数无效」

实测：请求体带后端不认识的字段（如旧版本收到 headers）
  → 400 10001「请求参数无效」，不含字段名
```

## 1. 未知字段提示

### 1.1 改动

`decodeBody` 解析 `json.Decoder` 的错误文本：

- 匹配 `json: unknown field "xxx"` → 返回
  `10001`，message=`请求体包含未知字段：xxx`
- 其它解码错误（类型不符、JSON 语法错）→ 保持 `请求参数无效`

同时适用于 integration 模块的三个写接口（接入创建/更新、端点创建/更新、凭据）。
不改变成功路径。

要求：

- 只回显字段名，不回显字段值
- 字段名长度截断到 64 字符
- 错误码仍为 10001（前端已按 message 展示）

## 2. 响应字段说明（原 BE-IDN-046）

### 2.1 表（迁移 000046）

```sql
ALTER TABLE integration_endpoint
  ADD COLUMN response_notes jsonb NOT NULL DEFAULT '{}'::jsonb;
```

结构（扁平，键为路径字符串，不递归）：

```json
{
  "code": "状态码，200 表示成功",
  "msg": "错误信息",
  "title": "视频标题",
  "images[].url": "图片地址"
}
```

- 键 ≤300 字符，值 ≤300 字符，最多 100 条
- 不强制键存在于 `response_sample`；sample 非空且键解析不到时**仅记警告日志**
- 返回按 key 升序；空对象返回 `{}`

### 2.2 接口

- 端点创建/更新接受 `response_notes`（对象，值必须字符串）
- 详情返回 `response_notes`（列表可省略以控制体积）
- 校验失败消息指明第几项：`响应说明的第 3 项路径不能超过 300 字符`
- OpenAPI：`object<string,string>`

### 2.3 端点契约说明

响应说明只用于人看，**不参与映射与同步**。

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 未知字段 | `{"headers":{}}` 在旧结构上 → 400，message 含 `headers` |
| 2 | 多个未知字段 | 只报第一个（解码器行为），message 稳定 |
| 3 | 类型错误 | 字段类型不符 → 仍为「请求参数无效」 |
| 4 | 语法错误 | 非法 JSON → 仍为「请求参数无效」 |
| 5 | 合法请求 | 既有全部请求行为不变 |
| 6 | 不回显值 | message 不含字段值 |
| 7 | 全量 | `verify` 通过 |
| 8 | 说明保存 | 两条 response_notes → 201，回读一致且按 key 升序 |
| 9 | 说明空值 | 不传或 `{}` → 返回 `{}` |
| 10 | 说明长度 | 键/值超 300 → 400 且指明第几项 |
| 11 | 说明数量 | 101 条 → 400 |
| 12 | 说明类型 | 值非字符串 → 400 |
| 13 | 样例不匹配 | sample 非空且键解析不到 → 201，仅警告日志 |
| 14 | 契约 | OpenAPI 双向一致 |

## 4. Codex prompt

```
实现 docs/tasks/BE-IDN-045-unknown-field.md。

分支：feat/be-idn-045-contract（从最新 main 1899b17 开）

必读：本卡 §0、internal/modules/integration/http.go（decodeBody 235 行）、
errors.go、既有测试

改动：
1. decodeBody 识别 unknown field 错误并返回字段名
2. 迁移 000046：response_notes jsonb 默认 {}
3. 端点创建/更新/详情支持 response_notes（map[string]string）
4. 校验：键/值 ≤300、≤100 条、值必须字符串，消息指明第几项
5. 返回按 key 升序；sample 非空且键解析不到仅警告
6. OpenAPI 更新

约束：
- 不回显字段值
- 错误码不变
- 不改现有字段语义\n- 不做递归结构\n- 不回显字段值

验收按卡片 §3 十四条逐条贴证据：\n- 第 2 条贴两次响应证明顺序稳定\n- 第 13 条贴警告日志与 201
完成后停下报告。
```
