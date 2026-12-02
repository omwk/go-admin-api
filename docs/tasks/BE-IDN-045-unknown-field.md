# BE-IDN-045 · 请求体未知字段的具体提示

- ID: BE-IDN-045
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.2 人日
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

## 1. 改动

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

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 未知字段 | `{"headers":{}}` 在旧结构上 → 400，message 含 `headers` |
| 2 | 多个未知字段 | 只报第一个（解码器行为），message 稳定 |
| 3 | 类型错误 | 字段类型不符 → 仍为「请求参数无效」 |
| 4 | 语法错误 | 非法 JSON → 仍为「请求参数无效」 |
| 5 | 合法请求 | 既有全部请求行为不变 |
| 6 | 不回显值 | message 不含字段值 |
| 7 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-045-unknown-field.md。

分支：feat/be-idn-045-unknown-field（从最新 main 9126ed7 开）

必读：本卡 §0、internal/modules/integration/http.go（decodeBody 235 行）、
errors.go、既有测试

改动：
1. decodeBody 识别 unknown field 错误并返回字段名
2. 其它解码错误保持原文案
3. 单测覆盖未知字段/类型错误/语法错误

约束：
- 不回显字段值
- 错误码不变
- 不改成功路径

验收按卡片 §2 七条逐条贴证据。
完成后停下报告。
```
