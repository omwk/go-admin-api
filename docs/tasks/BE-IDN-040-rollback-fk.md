# BE-IDN-040 · 修正 000042 / 000043 回滚顺序

- ID: BE-IDN-040
- 类型: 修复
- 仓库: 后端
- 状态: 待实现
- 预计: 0.2 人日
- 分支: `feat/be-idn-040-rollback-fk`
- 依赖: 无
- **例外授权**：本卡经明确批准，**允许修改两份已合并的 down 迁移**（AGENTS §3 的迁移不可变约定仅对 up 与已发布语义生效；down 脚本存在缺陷，必须修正）

---

## 0. 事实核对

```
1) 错误
   在已 seed 的库上回滚 000043：
   SQLSTATE 23503，约束 fk_sys_role_menu_menu

2) 000042_down 顺序
   DELETE FROM sys_menu ...                       ← 先删菜单
   DELETE FROM sys_role_permission ...            ← 再删角色权限
   问题：sys_role_menu 仍引用被删菜单

3) 000043_down 顺序
   同样的顺序缺陷（single permission）

4) 其它 down 迁移
   Get-ChildItem migrations/*.down.sql | Select-String 'delete from .*menu'
   → 仅 000042 与 000043 命中，其余无此问题
```

## 1. 改动

两份 down 在删除 `sys_menu` **之前**先删角色-菜单关联：

```sql
DELETE FROM sys_role_menu
WHERE menu_id IN (SELECT id FROM sys_menu WHERE permission_code IN (...));

DELETE FROM sys_menu WHERE permission_code IN (...);
DELETE FROM sys_role_permission WHERE ...;
DELETE FROM sys_permission WHERE ...;
```

- `000042`：三个 integration 权限码
- `000043`：`integration:call:read`
- 只删匹配菜单的关联，不 `DELETE FROM sys_role_menu` 全表

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 已 seed 库回滚 | 42→41 成功，无 23503 |
| 2 | 已 seed 库回滚 | 43→42 成功，无 23503 |
| 3 | 全链回滚 | 43 → 41 → 42 → 43 成功，dirty=false |
| 4 | 无残留 | 回滚后 `sys_menu`、`sys_role_menu`、`sys_permission`、`sys_role_permission` 中无对应记录 |
| 5 | 正向升级 | 再次 up 到 43 成功，菜单与权限恢复 |
| 6 | 回归测试 | 新增「seed 后回滚」集成测试，覆盖两个版本 |
| 7 | 全量 | `verify` 通过（含 BE-IDN-039 的第 5 项） |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-040-rollback-fk.md。

分支：feat/be-idn-040-rollback-fk（从最新 main 1d109e2 开）

本卡已获例外授权，可修改 000042/000043 的 down.sql；不要动任何 up.sql。

必读：本卡 §0、migrations/000042_integration.down.sql、
migrations/000043_integration_endpoint.down.sql、
internal/kernel/db 迁移测试、internal/bootstrap 既有的 seed 回滚测试

改动：
1. 两份 down 在删 sys_menu 前先删 sys_role_menu（按 permission_code 子查询）
2. 新增「已 seed 库回滚」集成测试：覆盖 43→42 与 42→41
3. 验证回滚后四张表均无残留，再正向升级恢复

约束：
- 不修改 up.sql
- 不做全表 DELETE
- 不改迁移编号

验收按卡片 §2 七条逐条贴证据：
- 第 1、2 条贴回滚输出与退出码
- 第 4 条贴回滚后的四表计数
完成后停下报告，不要做前端。
```
