# BE-IDN-039 · 对内接入菜单

- ID: BE-IDN-039
- 类型: 新增
- 仓库: 后端
- 状态: 待实现
- 预计: 0.2 人日
- 分支: `feat/be-idn-039-integration-menus`
- 依赖: BE-IDN-035 / 037（已合并）

---

## 0. 事实核对

```
1) 权限码（registry.go:15-17 + BE-IDN-037 新增）
   integration:list / manage / debug / call:read 均已存在
2) 菜单
   identity/seed_catalog.go 中无 integration / 开放平台「对内」条目
3) 前端页面路径约定（FE-IDN-018/020 已用简写 component）
   /system/... 与 /open-platform/...
```

## 1. 改动

新增一级目录「接入管理」与三个页面（component 用简写）：

```
接入管理 (dir, /integration, sort 6)
├ 接入定义  /integration/definitions  integration/definitions/index  integration:list      sort 1
├ 端点      /integration/endpoints    integration/endpoints/index    integration:list      sort 2
└ 调用日志  /integration/calls        integration/calls/index        integration:call:read sort 3
```

- 写入 `seed_pages` 覆盖守卫清单
- 所有权限码已存在，无需新增
- 菜单排序放在「开放平台」之后

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 菜单可见 | 超管 `/auth/menus` 含「接入管理」及三页，排序 1/2/3 |
| 2 | 权限过滤 | 无 `integration:list` 时只显示「调用日志」？不——应三项都不可见（calls 需要 call:read，也属同一模块）；给 `integration:call:read` 时仅日志可见 |
| 3 | 覆盖守卫 | 从 seed_pages 删除任一菜单 → 测试失败 |
| 4 | 幂等 | 重复 seed 不产生重复菜单 |
| 5 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-039-integration-menus.md。

分支：feat/be-idn-039-integration-menus（从最新 main 0c46517 开）

必读：本卡 §0、internal/modules/identity/seed_catalog.go、seed_pages_test.go

改动：
1. 新增「接入管理」目录与三个页面菜单（简写 component）
2. 写入覆盖清单
3. 不改接口、不加权限码

约束：
- 不硬编码租户 ID
- 幂等

验收按卡片 §2 五条逐条贴证据。
完成后停下报告，不要做前端。
```
