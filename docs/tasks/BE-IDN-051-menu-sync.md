# BE-IDN-051 · 菜单目录同步到所有租户

- ID: BE-IDN-051
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.4 人日
- 分支: `feat/be-idn-051-menu-sync`
- 依赖: BE-IDN-049 / 050（已合并）

---

## 0. 问题（已实测）

```
tenant 1  (default)  sys_menu = 42 行
tenant 26 (ceshi1)   sys_menu = 21 行
        → /billing/*、/integration/* 等后加菜单在 tenant 26 完全不存在
```

租户 26 的角色 `pt` 已有 118 条权限（含 `billing:wallet:list`），
但**菜单树里没有「计费管理」**，所以：

- 角色编辑页看不到这些菜单，无法勾选
- 登录后 `/auth/menus` 不返回计费菜单
- 前端提示「没有权限」

根因：

1. `cmd/cli seed` 只对平台租户 `tenant=1` 执行 `SeedMenus`
2. 新租户由**模板快照**创建，模板是旧快照，不含后来新增的菜单
3. 没有「把最新菜单目录同步给已有租户」的机制

## 1. 改动

### 1.1 新增目录同步能力

`identity` 模块增加一个只做「补齐」的入口：

```go
// SyncCatalog 把当前菜单与权限目录补齐到指定租户；
// 只插入缺失项，不修改、不删除已有项，不改变角色授权。
func (s *Service) SyncCatalog(ctx context.Context, tenant int64) (CatalogSyncResult, error)
```

- 菜单：复用 `SeedMenus`（按 path 幂等，已存在则跳过）
- 权限：复用 `SeedPermissions`（按 code 幂等）
- 返回 `{tenant_id, menus_added, permissions_added}`

### 1.2 CLI

```
go run ./cmd/cli menu-sync            # 所有 active 租户
go run ./cmd/cli menu-sync --tenant 26
```

- 逐租户执行，输出每个租户新增数量
- 单租户失败不中断其它租户，最后汇总并以非零退出
- `seed` 命令在完成 tenant 1 后自动对所有其它 active 租户执行一次同步
  （`seed` 语义变为「种子 + 目录同步」）

### 1.3 新租户

`ProvisionTenant` 在按模板写入菜单后，再执行一次 `SyncCatalog`，
保证新租户总是包含当前目录（模板差异仍然保留）。

### 1.4 不做

- 不删除租户已有菜单
- 不覆盖租户改过的菜单名称/排序/组件
- 不自动给角色授权（菜单出现后由管理员在角色页勾选）

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 补齐 | tenant 26 执行后 `/billing/*`、`/integration/*` 菜单存在 |
| 2 | 幂等 | 再次执行新增数为 0，行数不变 |
| 3 | 不覆盖 | 手动改过菜单名称后同步，名称不变 |
| 4 | 不删 | 租户自建菜单保留 |
| 5 | 权限补齐 | 缺失权限被补齐；已有权限不重复 |
| 6 | seed 集成 | `seed` 后其它租户自动补齐 |
| 7 | 新租户 | 用旧模板创建的新租户仍包含最新目录 |
| 8 | 单租户失败 | 其它租户继续；最终退出非零并列出失败租户 |
| 9 | 角色页可见 | 同步后租户 26 的角色编辑接口返回计费菜单节点 |
| 10 | 全量 | `verify` 通过 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-051-menu-sync.md。

分支：feat/be-idn-051-menu-sync（从最新 main e641b85 开）

必读：本卡 §0、internal/modules/identity/seed.go（Service.Run）、
internal/bootstrap/identity_seed.go、identity_seed_catalog.go、
internal/modules/identity/tenant 相关（ProvisionTenant / materializeMenus）、
cmd/cli 命令注册方式

改动：
1. identity.Service.SyncCatalog（菜单+权限幂等补齐，不覆盖不删除）
2. cmd/cli menu-sync（全部/指定租户，逐租户汇总）
3. seed 完成后对其余 active 租户同步
4. ProvisionTenant 在模板写入后同步目录
5. 测试：补齐、幂等、不覆盖、不删、权限、新租户、失败继续

约束：
- 不改变现有菜单/权限语义
- 不自动授权角色
- 不删除租户数据

验收按卡片 §2 十条逐条贴证据：
- 第 1、2 条贴 tenant 26 同步前后行数与新增数
- 第 3 条贴改过的名称在同步后仍保留
完成后停下报告，不要做前端。
```
