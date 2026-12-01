# 本地开发启动脚本（Windows / PowerShell）
#
# 作用：加载仓库根目录 .env，补齐开发默认值，再执行目标命令。
# 背景：应用与 make 都不会自动加载 .env（README §快速开始），
#       手工 export 容易漏键，导致启动报 "db.dsn is required"。
#
# 用法：
#   pwsh -File scripts/dev.ps1 migrate     # 迁移到最新版本
#   pwsh -File scripts/dev.ps1 seed        # 同步权限 / 菜单 / 管理员
#   pwsh -File scripts/dev.ps1 api         # 启动 API（前台）
#   pwsh -File scripts/dev.ps1 worker      # 启动 worker（另开终端，前台）
#
param(
    [Parameter(Position = 0)]
    [ValidateSet('migrate', 'seed', 'api', 'worker')]
    [string]$Target = 'api'
)

$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$envFile = Join-Path $root '.env'

if (-not (Test-Path $envFile)) {
    throw "缺少 $envFile；请先复制 .env.example 并填入真实连接。"
}

# 只加载 KEY=VALUE 行，忽略注释与空行；不覆盖已存在的进程环境变量。
Get-Content $envFile -Encoding UTF8 | ForEach-Object {
    if ($_ -match '^\s*([A-Z_][A-Z0-9_]*)\s*=\s*(.*)$') {
        $key = $matches[1]
        $value = $matches[2].Trim()
        if (-not [Environment]::GetEnvironmentVariable($key, 'Process')) {
            [Environment]::SetEnvironmentVariable($key, $value, 'Process')
        }
    }
}

# 开发默认值：只在缺失时补齐，显式配置优先。
if (-not $env:CH_DB_DSN -and $env:TEST_DATABASE_URL) { $env:CH_DB_DSN = $env:TEST_DATABASE_URL }
if (-not $env:CH_REDIS_ADDR) { $env:CH_REDIS_ADDR = '127.0.0.1:16379' }
if (-not $env:CH_APP_ENV) { $env:CH_APP_ENV = 'dev' }
if (-not $env:CH_APP_HTTP_ADDR) { $env:CH_APP_HTTP_ADDR = ':18080' }

if (-not $env:CH_DB_DSN) {
    throw 'CH_DB_DSN 为空：请在 .env 写入 CH_DB_DSN 或 TEST_DATABASE_URL。'
}

$commands = @{
    migrate = @('run', './cmd/cli', 'migrate', 'up')
    seed    = @('run', './cmd/cli', 'seed')
    api     = @('run', './cmd/api')
    worker  = @('run', './cmd/worker')
}

Write-Host "[dev] target=$Target env=$($env:CH_APP_ENV) addr=$($env:CH_APP_HTTP_ADDR) redis=$($env:CH_REDIS_ADDR)"
Push-Location $root
$code = 1
try {
    & go @($commands[$Target])
    $code = $LASTEXITCODE
} finally {
    Pop-Location
}
exit $code
