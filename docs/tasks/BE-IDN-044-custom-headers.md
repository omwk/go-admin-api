# BE-IDN-044 · 接入与端点的自定义请求头

- ID: BE-IDN-044
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 1 人日
- 分支: `feat/be-idn-044-custom-headers`
- 依赖: BE-IDN-035/037（已合并）

---

## 0. 事实核对

```
1) EndpointInput 无 headers 字段（internal/modules/integration/types.go）
2) 请求构建只有两处：
   调试 debug.go:49-56   Content-Type → applyAuth
   同步 sync_adapter.go:136-165   同上
3) applyAuth 支持 api_key(header/query) / bearer / basic（credentials.go:212）
   → 只能表达「一个密钥头」，无法表达 Accept / API-Version / Referer 等
```

结论：**需要自定义请求头，但不是「任意头随便填」**——要区分普通头与凭据头。

## 1. 设计

### 1.1 两层

| 层 | 用途 | 例 |
|---|---|---|
| 接入定义 `headers` | 该 API 所有端点通用 | `Accept: application/json`、`X-API-Version: 2` |
| 端点 `headers` | 单个端点覆盖/追加 | `Accept: text/plain` |

合并顺序：接入头 → 端点头（同名覆盖）→ `Content-Type`（未显式指定时按有无 body 设置）→ 认证头（**最后应用，不可被覆盖**）。

### 1.2 允许与禁止

允许：合法 HTTP 头名（RFC 7230 token，≤64），值 ≤1024，无 CR/LF，最多 20 条。

禁止（400 并指明）：

```
Host  Content-Length  Transfer-Encoding  Connection
Authorization  Cookie  Set-Cookie
```

- `Authorization` 由认证配置生成，避免两处冲突
- Cookie 暂不支持（需要会话管理，属于另一个能力）

### 1.3 密钥不要放头里

`headers` **明文存储并原样返回**（编辑需要）。UI 必须提示：

> 需要密钥的请求头（如 `X-Api-Key`）请在「认证」里配置，不要写在这里。

认证配置已支持 `api_key` + `location=header` + 自定义头名，覆盖了单密钥场景。

## 2. 改动

### 2.1 表（迁移 000045）

```sql
ALTER TABLE integration
  ADD COLUMN headers jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE integration_endpoint
  ADD COLUMN headers jsonb NOT NULL DEFAULT '{}'::jsonb;
```

down 删除两列。

### 2.2 接口

- `POST/PUT /admin/integrations` 增加 `headers`（可选，缺省 `{}`）
- `POST/PUT /admin/integrations/{id}/endpoints` 增加 `headers`
- 详情/列表返回 `headers`
- 校验见 §1.2；错误信息具体到「头名」与原因

### 2.3 请求构建

两处构建统一调用一个函数：

```go
func applyHeaders(req *http.Request, integration, endpoint map[string]string, hasBody bool)
```

- 先写接入头，再写端点头（覆盖）
- 若未显式给 `Content-Type` 且有 body → `application/json`
- 最后 `applyAuth`
- 头名大小写不敏感（按 `http.CanonicalHeaderKey` 归一）

### 2.4 调试响应

调试结果的 `request` 增加：

```json
"headers": { "Accept": "application/json", "X-API-Version": "2" }
```

- 只回显「自定义头 + Content-Type」，**不回显 Authorization 与凭据头**
- 用于排查「我明明配了头为什么没生效」

### 2.5 审计

- 更新接入/端点时，审计 before/after 只记头名，不记值（值可能是内部标识，但避免无谓扩散）

## 3. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 接入头生效 | 设置 `Accept` 后，调试与同步请求都带上 |
| 2 | 端点头覆盖 | 接入 `Accept: a`，端点 `Accept: b` → 实际 `b` |
| 3 | 合并 | 接入 1 条 + 端点 1 条 → 两条都发送 |
| 4 | 认证优先 | 端点头里写 `Authorization` → 400（禁止） |
| 5 | 保留字 | Host / Content-Length / Cookie 等 → 400 且指明头名 |
| 6 | 非法头 | 名含空格或值含换行 → 400 |
| 7 | 数量与长度 | 21 条 / 值 1025 字符 → 400 |
| 8 | 大小写 | `accept` 与 `Accept` 视为同名，后者覆盖前者 |
| 9 | 调试回显 | request.headers 含自定义头，不含 Authorization |
| 10 | 同步路径 | 同步实际请求带上自定义头（httptest 断言） |
| 11 | 兼容 | 不传 headers 时行为与现在完全一致 |
| 12 | 审计 | before/after 只有头名 |
| 13 | 契约 | OpenAPI 双向一致 |
| 14 | 全量 | `verify` 通过 |

## 4. 不做

- 端点级 Cookie / 会话
- 头值加密（密钥请用认证配置）
- 按请求动态计算签名头

## 5. Codex prompt

```
实现 docs/tasks/BE-IDN-044-custom-headers.md。

分支：feat/be-idn-044-custom-headers（从最新 main 771ee81 开）

必读：本卡 §0、internal/modules/integration/types.go、
debug.go（请求构建 49-56）、sync_adapter.go（136-165）、
credentials.go（applyAuth）、migrations/000044_integration_sync.up.sql

改动：
1. 迁移 000045：integration.headers / integration_endpoint.headers
2. 校验：RFC token 头名、值无 CR/LF、≤20 条、≤1024、禁止保留头
3. 请求构建统一 applyHeaders（接入 → 端点覆盖 → Content-Type → 认证最后）
4. 调试返回 request.headers（不含 Authorization）
5. 审计只记头名
6. OpenAPI 更新

约束：
- 不改变未配置 headers 时的行为
- Authorization 只能由认证配置产生
- 不新增依赖

验收按卡片 §3 十四条逐条贴证据：
- 第 5 条逐个保留头贴 400 与本头名
- 第 10 条贴 httptest 收到的头
完成后停下报告，不要做前端。
```
