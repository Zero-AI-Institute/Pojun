# backup-windows.ps1 — Pojun Windows Docker 备份：pgdata + pojun-data 双卷 + sha256 自检。
#
# 工程审查 PJ-002 整改：此前的 Windows 备份命令只打包 pojun-data（应用数据卷），
# PostgreSQL 数据卷（pgdata，全部任务/发现/配置的真实存储）完全不在备份范围内。
# 本脚本两个卷都备，并生成 SHA256SUMS 清单 + 立即回读自检。
#
# 用法（在 compose 项目根目录，即 docker-compose.yml 所在目录执行）：
#   powershell -ExecutionPolicy Bypass -File scripts\backup-windows.ps1                # 默认 .\backups
#   powershell ... .\scripts\backup-windows.ps1 -Out D:\pojun-backups -Keep 7
#
# 恢复：先停 pojun 应用容器（postgres 可保留），再用配套 restore 步骤
# （见 docs/部署手册.md §Windows Docker 备份与恢复）。
param(
    [string]$Project = "pojun",     # compose 项目名（默认目录名；docker compose -p）
    [string]$Out = "",
    [int]$Keep = 0                  # 保留最近 N 份，0=全部保留
)
$ErrorActionPreference = "Stop"

if ($Out -eq "") { $Out = Join-Path (Get-Location) "backups" }
$TS = Get-Date -Format "yyyyMMdd-HHmmss"
$BK = Join-Path $Out "backup-$TS"
New-Item -ItemType Directory -Force -Path $BK | Out-Null

function Fail($msg) { Write-Host "[backup-win] 错误：$msg" -ForegroundColor Red; exit 1 }

docker version --format '{{.Server.Version}}' 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { Fail "Docker Desktop/引擎未运行" }

# 卷名 = <项目名>_<卷名>（compose 自动前缀）；与 docker compose ls 的项目名一致。
$PgVol = "${Project}_pgdata"
$DataVol = "${Project}_pojun-data"
foreach ($v in @($PgVol, $DataVol)) {
    docker volume inspect $v 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Write-Host "[backup-win] 警告：卷 $v 不存在（未用过该卷？），跳过"
    }
}

# ---- 1) pgdata 卷（数据库真实存储）------------------------------------------
# 用容器内 pg_dump 代替拷卷：热拷 pgdata 目录可能撞上 WAL 半写状态；
# dump 产物跨 PG 大版本可用性也更好。容器名按 compose 约定 <项目>-postgres-1。
$PgContainer = "${Project}-postgres-1"
$running = (docker inspect -f '{{.State.Running}}' $PgContainer 2>$null)
if (-not $running -or $running.Trim() -ne "true") {
    Fail "postgres 容器 $PgContainer 未运行；请先 docker compose start postgres 再备份（不要热拷 pgdata 卷）"
}
# 容器内 POSTGRES_USER 以其 env 为准（默认 pojun）。
$PgUser = (docker exec $PgContainer printenv POSTGRES_USER 2>$null)
if (-not $PgUser) { $PgUser = "pojun" }
$dbFile = Join-Path $BK "db.sql"
cmd /c "docker exec $PgContainer pg_dump -U $PgUser pojun" | Out-File -Encoding utf8 $dbFile
if ($LASTEXITCODE -ne 0) { Fail "pg_dump 失败（容器 $PgContainer）" }
if ((Get-Item $dbFile).Length -lt 1KB) { Fail "db.sql 过小（导出失败？）" }
$tables = (Select-String -Path $dbFile -Pattern "^CREATE TABLE" -AllMatches).Count
if ($tables -lt 1) { Fail "dump 中没有 CREATE TABLE（导出了空库？）" }
Write-Host "[backup-win] 数据库导出 OK（$tables 张表）"

# ---- 2) pojun-data 卷（应用数据）--------------------------------------------
docker run --rm -v "${DataVol}:/data" -v "${BK}:/backup" alpine sh -c "tar czf /backup/pojun-data.tgz -C /data . "
if ($LASTEXITCODE -ne 0) { Fail "pojun-data 卷打包失败" }
$entries = docker run --rm -v "${DataVol}:/data" alpine sh -c "find /data -type f | wc -l"
Write-Host "[backup-win] pojun-data.tgz：$entries 个文件"

# ---- 3) sha256 清单 + 回读自检 ----------------------------------------------
Get-ChildItem $BK -File | ForEach-Object {
    $h = (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower()
    "$h  $($_.Name)" | Out-File (Join-Path $BK "SHA256SUMS") -Append -Encoding ascii
}
# 回读自检
Get-Content (Join-Path $BK "SHA256SUMS") | ForEach-Object {
    $parts = $_ -split "\s+", 2
    $name = $parts[1].Trim()
    $want = $parts[0]
    $got = (Get-FileHash (Join-Path $BK $name) -Algorithm SHA256).Hash.ToLower()
    if ($got -ne $want) { Fail "sha256 自检失败：$name" }
}
Write-Host "[backup-win] SHA256SUMS 生成并回读自检通过"

# ---- 4) 保留策略 -------------------------------------------------------------
if ($Keep -gt 0) {
    $old = Get-ChildItem $Out -Directory -Filter "backup-*" | Sort-Object Name
    if ($old.Count -gt $Keep) {
        $old | Select-Object -First ($old.Count - $Keep) | ForEach-Object {
            Remove-Item -Recurse -Force $_.FullName
            Write-Host "[backup-win] 清理旧备份：$($_.FullName)"
        }
    }
}

Write-Host "[backup-win] 备份完成：$BK"
