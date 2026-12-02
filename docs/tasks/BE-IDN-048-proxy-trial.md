# BE-IDN-048 · 代理路由的在线试调与保存校验

- ID: BE-IDN-048
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.4 人日
- 分支: `feat/be-idn-048-proxy-trial`
- 依赖: BE-IDN-047（已合并 #89）

---

## 0. 事实核对

```
1) 在线试调仍走静态能力校验（internal/modules/gateway/try.go:83-87）
   capability, _, ok := matchCapability(r)
   if !ok || capability.Code != route.Capability || capability.Path != route.Path {
       return nil, Invalid()
   }
   → matchCapability 只认 Capabilities() 里的两条内置路由
   → 代理路由必然 400

实测：
  POST /admin/api-clients/13/try {"route_id":1}   → 200（内置）
  POST /admin/api-clients/13/try {"route_id":11}  → 400 请求参数无效（代理）

2) 路由保存时 billing_mode 未在应用层校验
   传 "metered"（数据库约束只允许 free/per_call/package）
   → INSERT 触发 check 约束 → 被映射成 503「服务暂不可用」
   而不是 400 与具体原因
```

## 1. 改动

### 1.1 试调支持代理路由

`trialRequest` 中：

```go
if route.RouteType == "proxy" {
    // 代理路由没有静态 capability；仍校验路径前缀、方法、host 等
} else {
    // 现有 matchCapability 校验保持不变
}
```

- 代理路由试调仍走真实鉴权链（`signTrial`）与授权检查
- 参数由 `in.Query` / `in.Body` 传入，再经代理参数白名单校验
- 试调不计费（现有语义不变）

### 1.2 路由保存参数校验前移

`validateRoute`（或 handler）增加：

- `billing_mode` ∈ `free` / `per_call` / `package`，否则 400
  `计费方式必须是 free、per_call 或 package`
- `visibility` ∈ `public` / `private`（已有）
- 代理路由 `price_cents >= 0`、`units_per_call > 0`

避免再把数据库约束错误暴露成 503。

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 代理试调 | `try` 代理路由 → 200，含上游响应与耗时 |
| 2 | 代理试调参数 | 缺必填参数 → 结果内 400 与具体 message |
| 3 | 内置试调回归 | 内置路由 try 行为不变 |
| 4 | 授权检查 | 未授权客户端 try 代理路由 → 403 结果 |
| 5 | 计费 | 试调不产生 meter 记录（现有语义） |
| 6 | 非法计费方式 | `billing_mode=metered` → 400 且消息含允许值（不再 503） |
| 7 | 非法可见性 | `visibility=xxx` → 400 |
| 8 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-048-proxy-trial.md。

分支：feat/be-idn-048-proxy-trial（从最新 main 9cf1821 开）

必读：本卡 §0、internal/modules/gateway/try.go、
internal/modules/gateway/admin_http.go（validateRoute）、
internal/bootstrap/gateway_routes.go（SaveRoute）

改动：
1. trialRequest 对 route_type=proxy 跳过静态 capability 校验
   （保留路径前缀/方法/host 校验）
2. 路由保存前校验 billing_mode 与 visibility，返回 400 具体消息
3. 测试：代理路由 try 成功、缺参、未授权、内置回归、非法计费方式

约束：
- 内置路由 try 行为不变
- 试调仍不计费
- 不回显上游请求细节

验收按卡片 §2 八条逐条贴证据：
- 第 1 条贴 try 返回的 status_code 与响应片段
- 第 6 条贴 400 与新 message
完成后停下报告，不要做前端。
```
