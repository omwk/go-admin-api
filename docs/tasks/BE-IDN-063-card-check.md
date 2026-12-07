# BE-IDN-063 · 任务卡自检脚本

- ID: BE-IDN-063
- 类型: 工具
- 仓库: 后端
- 状态: 待实现
- 预计: 0.5 人日
- 分支: `feat/be-idn-063-card-check`
- 依赖: 无

---

## 0. 背景

近期多张卡在实现阶段被退回，原因都是**卡片内容与代码不一致**：

```
文件路径不存在（internal/modules/billing/ledger.go 等）
表字段不存在（wallet_txn.app_id）
函数行为假设错误（SeedMenus 会更新已有行）
卡片未提交就引用
```

每次退回都消耗一轮对话。需要一个发卡前的机械检查。

## 1. 脚本

`scripts/check-card.ps1`

```
pwsh -File scripts/check-card.ps1 docs/tasks/BE-IDN-062-portal-route-detail.md
```

输出：

```
[OK]   docs/tasks/...
[FAIL] internal/modules/billing/ledger.go            文件不存在
[FAIL] migrations/000049_wallet_cleanup.up.sql        编号与 000049_wallet_cleanup 冲突
[WARN] wallet_txn.app_id                              表中无此列
结果：2 错误 1 警告
```

### 1.1 检查项

1. **文件路径**：卡片中所有反引号包裹、且符合
   `(internal|cmd|migrations|api|docs|scripts)/...` 的路径，逐个 `Test-Path`
2. **迁移编号**：`migrations/0000NN_*` 的编号在目录中唯一
3. **表字段**：形如 `` `wallet.account_id` `` 的引用
   - 通过 `docker exec deploy-postgres-1 psql` 查 `information_schema.columns`
   - 连不上数据库时降级为 WARN，不算失败
4. **卡片提交**：卡片文件必须在 `git ls-files` 中（已跟踪），否则 FAIL

### 1.2 参数

```
-CardPath <path>        必填，可多个
-SkipDatabase           跳过表字段检查
```

退出码：有 FAIL → 1；仅 WARN → 0。

### 1.3 路径提取规则

```powershell
# 反引号内容，且以已知目录开头、含扩展名
`(?:internal|cmd|migrations|api|docs|scripts)/[^`\s]+\.(?:go|sql|yaml|yml|md|vue|ts|ps1|json)`
```

- 忽略示例代码块（三个反引号围栏内）中的路径
- 忽略 `<...>` 占位符

## 2. 验收

| # | 项 | 断言 |
|---|---|---|
| 1 | 正常卡片 | 对 BE-IDN-062 运行输出 0 错误 |
| 2 | 不存在路径 | 构造坏卡 → FAIL 并列出路径 |
| 3 | 字段缺失 | 卡片写 `wallet.app_id` → FAIL |
| 4 | 字段存在 | 写 `wallet.account_id` → OK |
| 5 | 迁移冲突 | 两个卡引用同编号 → FAIL |
| 6 | 未跟踪卡片 | 未 `git add` 的卡 → FAIL |
| 7 | 代码块忽略 | 围栏内的示例路径不参与检查 |
| 8 | 退出码 | 有错误 1，仅警告 0 |
| 9 | 跳过数据库 | `-SkipDatabase` 时字段检查为 WARN |
| 10 | 文档 | README 增加一行用法 |

## 3. Codex prompt

```
实现 docs/tasks/BE-IDN-063-card-check.md。

分支：feat/be-idn-063-card-check（从最新 main 79507e6 开）

必读：本卡、scripts/ 现有 PowerShell 脚本风格（dev.ps1、verify.ps1）

改动：
1. 新增 scripts/check-card.ps1
2. 路径、迁移编号、表字段、git 跟踪四项检查
3. 支持 -CardPath / -SkipDatabase
4. README 增加用法

约束：
- PowerShell 5.1 兼容（UTF-8 BOM）
- 不依赖新增模块
- 数据库不可用时降级 WARN

验收按卡片 §2 十条逐条贴证据：
- 第 1 条贴 BE-IDN-062 的完整输出
- 第 2、3 条构造坏卡后贴输出
完成后停下报告，不要做前端。
```
