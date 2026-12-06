# BE-IDN-059 · 菜单目录同步到所有租户

- ID: BE-IDN-059
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.4 人日
- 分支: `feat/be-idn-059-menu-sync`
- 依赖: 无

---

## 0. 问题（已实测）

```
tenant 1  sys_menu = 42
tenant 26 sys_menu = 21
→ /billing/*、/integration/*、/open-platform/* 在 tenant 26 不存在
→ 角色页无法勾选，登录后 /auth/menus 不返回
```

根因：

1. `cmd/cli seed` 只对 tenant 1 执行 `SeedMenus`
2. 新租户按模板快照创建，模板是旧快照
3. 没有「把最新目录同步给已有租户」的机制

## 1. 改动

### 1.1 目录同步（**不能复用 SeedMenus / SeedPermissions**）

实测：`seedStore.SeedMenus` 对已存在菜单执行全字段 `Updates`；
`SeedPermissions` 冲突时更新 name/module/type。
二者都会覆盖租户修改，不能用于同步。

新增**只插入**的路径：

```go
// seedStore 新增
SyncMenus(ctx, tenant int64, rows []repo.SeedMenu) (added int, err error)
SyncPermissions(ctx, tenant int64, rows []model.Permission) (added int, err error)

// identity.SeedService 新增
SyncCatalog(ctx context.Context, tenant int64) (CatalogSyncResult, error)
```

- `SyncMenus`：按 `(tenant_id, path)` 查存在则跳过；不存在才 Insert，
  父级按已存在/本次新建的 ID 解析（保持 `seedMenus()` 顺序）
- `SyncPermissions`：`OnConflict{tenant_id, code}.DoNothing`
- 不修改、不删除、不授权
- 返回 `{tenant_id, menus_added, permissions_added}`

### 1.2 CLI

```
go run ./cmd/cli menu-sync              # 所有 active 租户
go run ./cmd/cli menu-sync --tenant 26
```

- 单租户失败不中断其它租户，最后汇总并非零退出
- `seed` 完成后自动对其余 active 租户执行一次

### 1.3 新租户

`ProvisionTenant` 按模板写入后，再执行 `SyncCatalog`。

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 补齐 | tenant 26 执行后 `/billing/*`、`/integration/*` 存在 |
| 2 | 幂等 | 再次执行新增 0，行数不变 |
| 3 | 不覆盖 | 手改菜单名称后同步，名称不变 |
| 4 | 不删 | 租户自建菜单保留 |
| 5 | 权限补齐 | 缺失权限补齐；已有不重复 |
| 6 | seed 集成 | `seed` 后其它租户自动补齐 |
| 7 | 新租户 | 用旧模板创建的新租户仍含最新目录 |
| 8 | 失败继续 | 单租户失败，其它继续；退出非零并列出 |
| 9 | 角色页可见 | 同步后租户 26 的角色编辑接口返回计费菜单节点 |
| 10 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-059-menu-sync.md。

分支：feat/be-idn-059-menu-sync（从最新 main c0d2c22 开）

必读：本卡、internal/modules/identity/seed.go（Service.Run）、
internal/bootstrap/identity_seed.go、internal/modules/identity/seed_catalog.go、internal/modules/identity/seed.go（SeedService）、
ProvisionTenant / materializeMenus、cmd/cli/main.go

改动：
1. identity.SeedService.SyncCatalog + seedStore.SyncMenus/SyncPermissions（只插入）
2. cmd/cli menu-sync（全部/指定租户，失败继续）
3. seed 后同步其它 active 租户
4. ProvisionTenant 在模板写入后同步
5. 测试：补齐、幂等、不覆盖、不删、权限、新租户、失败继续

约束：
- 不修改/删除租户已有菜单
- 不自动给角色授权

验收按卡片 §2 十条逐条贴证据：
- 第 1、2 条贴 tenant 26 同步前后行数与新增数
完成后停下报告，不要做前端。
```
