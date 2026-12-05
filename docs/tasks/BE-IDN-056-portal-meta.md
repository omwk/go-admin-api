# BE-IDN-056 · 前台元信息接口

- ID: BE-IDN-056
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 0.2 人日
- 分支: `feat/be-idn-056-portal-meta`
- 依赖: BE-IDN-055（已合并）

---

## 0. 问题

前台「文档」页需要展示网关基地址（用于 curl 示例），但
`GET /admin/gateway/info` 要求 `gateway:client:list`，普通前台用户没有该权限。

## 1. 改动

```
GET /api/v1/portal/meta
→ { public_base_url, signature_version: "2" }
```

- 路由组同 portal：仅 JWTAuth，无权限码
- `public_base_url` 取现有 gateway 配置（与 admin/gateway/info 相同来源）
- 不返回 allowed_origins 等内部配置
- OpenAPI 更新

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 普通用户可读 | 无任何 RBAC 权限的用户 GET → 200 |
| 2 | 值与配置一致 | 与 `/admin/gateway/info` 的 public_base_url 相同 |
| 3 | 匿名 | 无 token → 401 |
| 4 | 契约 | OpenAPI 双向一致 |
| 5 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-056-portal-meta.md。

分支：feat/be-idn-056-portal-meta（从最新 main 3aa41a1 开）

必读：本卡、internal/modules/portal/（路由组与 handler）、
internal/modules/gateway/admin_http.go（gateway/info 的配置来源）

改动：
1. GET /api/v1/portal/meta（JWTAuth，无权限码）
2. 返回 public_base_url 与 signature_version
3. OpenAPI 更新

约束：
- 不返回 CORS/内部配置
- 复用现有配置读取，不新起配置项

验收按卡片 §2 五条逐条贴证据。
完成后停下报告，不要做前端。
```
