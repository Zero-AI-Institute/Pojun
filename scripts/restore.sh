#!/usr/bin/env bash
# restore.sh — Pojun 恢复：先校验 sha256，再逐项还原数据库/数据目录/配置密钥。
#
# 与 backup.sh 配对使用（工程审查 PJ-002/PJ-003 整改）。任何一步失败即非零退出；
# 数据库还原会 DROP 现有库——**必须显式 --yes**，并且建议先停服务：
#   systemctl stop pojun pojun-hostd   （二进制安装）
#   docker compose ... stop pojun      （Docker 安装，只停应用，postgres 保留）
#
# 用法（参数与 backup.sh 同一套口径）：
#   systemctl stop pojun pojun-hostd
#   scripts/restore.sh --backup /var/backups/pojun/backup-20261225-030000 \
#       --dsn 'postgres://pojun:PW@127.0.0.1:5432/pojun?sslmode=disable' --yes
#   scripts/restore.sh --backup ... --as-postgres pojun --yes
#
# 参数：
#   --backup DIR     备份目录（必须含 SHA256SUMS）
#   --data-dir DIR   应用数据目录（默认 /opt/pojun/data）
#   --config-dir DIR 配置目录（默认 /opt/pojun）
#   --dsn DSN        libpq 连接串（或 --as-postgres DB）
#   --as-postgres DB peer 认证场景的库名（还原到该库）
#   --docker-exec NAME 容器路径：psql 经 `docker exec -i NAME` 执行（Docker 部署形态，
#                      宿主机没有 psql 客户端时；配 --db/--db-user）
#   --db NAME / --db-user NAME  容器路径下的库名/用户（默认 pojun/pojun）
#   --yes            确认执行（会 DROP 并重建数据库）
set -euo pipefail

BACKUP=""
DATA_DIR=/opt/pojun/data
CONFIG_DIR=/opt/pojun
DSN="${POJUN_PG_DSN:-}"
AS_POSTGRES_DB=""
DOCKER_EXEC=""
DOCKER_DB="pojun"
DOCKER_DB_USER="pojun"
ASSUME_YES=0

die() { echo "[restore] 错误：$*" >&2; exit 1; }
log() { echo "[restore] $*"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --backup) BACKUP="$2"; shift 2 ;;
    --data-dir) DATA_DIR="$2"; shift 2 ;;
    --config-dir) CONFIG_DIR="$2"; shift 2 ;;
    --dsn) DSN="$2"; shift 2 ;;
    --as-postgres) AS_POSTGRES_DB="$2"; shift 2 ;;
    --docker-exec) DOCKER_EXEC="$2"; shift 2 ;;
    --db) DOCKER_DB="$2"; shift 2 ;;
    --db-user) DOCKER_DB_USER="$2"; shift 2 ;;
    --yes) ASSUME_YES=1; shift ;;
    *) die "未知参数：$1" ;;
  esac
done

[[ -n "$BACKUP" ]] || die "必须指定 --backup <目录>"
[[ -d "$BACKUP" ]] || die "备份目录不存在：$BACKUP"
[[ -f "$BACKUP/SHA256SUMS" ]] || die "缺少 SHA256SUMS（不完整的备份，拒绝还原）"
[[ -n "$DSN" || -n "$AS_POSTGRES_DB" || -n "$DOCKER_EXEC" ]] || die "未提供数据库连接：--dsn / POJUN_PG_DSN / --as-postgres / --docker-exec"
[[ "$ASSUME_YES" -eq 1 ]] || die "还原会 DROP 并重建数据库、覆盖数据目录：确认请加 --yes"

# ---- 1) 完整性校验先行：校验不过，一个字节都不动 ------------------------------
log "校验备份完整性..."
( cd "$BACKUP" && sha256sum -c SHA256SUMS --quiet ) || die "SHA256 校验失败——备份已损坏，中止还原"

# ---- 2) 数据库 ---------------------------------------------------------------
DB_NAME=""
if [[ -n "$DOCKER_EXEC" ]]; then
  DB_NAME="$DOCKER_DB"
elif [[ -n "$AS_POSTGRES_DB" ]]; then
  DB_NAME="$AS_POSTGRES_DB"
else
  # 从 DSN 提取库名（URL path 或 keyword=value 两种形态）。
  DB_NAME=$(sed -n 's#^.*/\([^/?]*\)(\?.*)?$#\1#p' <<<"$DSN")
  [[ -n "$DB_NAME" ]] || DB_NAME=$(awk '{for(i=1;i<=NF;i++) if($i=="dbname") print $(i+1)}' <<<"$DSN")
fi
[[ -n "$DB_NAME" ]] || die "无法从连接信息解析库名"

log "还原数据库 $DB_NAME（DROP 后重建）..."
if [[ -n "$DOCKER_EXEC" ]]; then
  # Docker 形态：DROP/CREATE 必须连 postgres 维护库执行，灌数据连目标库。
  docker exec "$DOCKER_EXEC" psql -U "$DOCKER_DB_USER" -d postgres -q -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$DB_NAME' AND pid<>pg_backend_pid()"
  docker exec "$DOCKER_EXEC" psql -U "$DOCKER_DB_USER" -d postgres -q -c "DROP DATABASE IF EXISTS \"$DB_NAME\""
  docker exec "$DOCKER_EXEC" psql -U "$DOCKER_DB_USER" -d postgres -q -c "CREATE DATABASE \"$DB_NAME\""
  zcat "$BACKUP/db.sql.gz" | docker exec -i "$DOCKER_EXEC" psql -v ON_ERROR_STOP=1 -U "$DOCKER_DB_USER" -d "$DB_NAME" -q
elif [[ -n "$AS_POSTGRES_DB" ]]; then
  sudo -n -u postgres psql -d postgres -q -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$DB_NAME' AND pid<>pg_backend_pid()"
  sudo -n -u postgres psql -d postgres -q -c "DROP DATABASE IF EXISTS \"$DB_NAME\""
  sudo -n -u postgres psql -d postgres -q -c "CREATE DATABASE \"$DB_NAME\""
  zcat "$BACKUP/db.sql.gz" | sudo -n -u postgres psql -v ON_ERROR_STOP=1 -d "$DB_NAME" -q
else
  psql "$DSN" -q -c "SELECT 1" >/dev/null 2>&1 || die "DSN 无法连接"
  # DROP 必须连 postgres 维护库执行（PG 禁止 drop 当前连接的库）——演练时实测：
  # 直接在目标库连接上 DROP 报 cannot drop the currently open database。
  adminDSN="${DSN%%\?*}"
  adminDSN="${adminDSN%/*}/postgres"
  psql "$adminDSN" -q -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$DB_NAME' AND pid<>pg_backend_pid()"
  psql "$adminDSN" -q -c "DROP DATABASE IF EXISTS \"$DB_NAME\""
  psql "$adminDSN" -q -c "CREATE DATABASE \"$DB_NAME\""
  zcat "$BACKUP/db.sql.gz" | psql -v ON_ERROR_STOP=1 "$DSN" -q
fi
N=$( (zcat "$BACKUP/db.sql.gz" | grep -c '^CREATE TABLE') || true )
log "数据库还原 OK（${N} 张表）"

# ---- 3) 数据目录 -------------------------------------------------------------
shopt -s nullglob
tars=( "$BACKUP"/data-*.tar.gz )
if [[ ${#tars[@]} -eq 0 ]]; then
  log "备份中没有数据目录归档，跳过"
else
  mkdir -p "$DATA_DIR"
  for t in "${tars[@]}"; do
    log "还原 $(basename "$t") → $DATA_DIR"
    tar -xzf "$t" -C "$DATA_DIR"
  done
fi

# ---- 4) 配置与密钥 -----------------------------------------------------------
for f in config.json jwt.key; do
  if [[ -f "$BACKUP/$f" ]]; then
    cp -p "$BACKUP/$f" "$CONFIG_DIR/$f"
    chmod 600 "$CONFIG_DIR/$f" 2>/dev/null || true
    log "已还原 $f"
  fi
done

log "恢复完成。启动服务：systemctl start pojun pojun-hostd（或 docker compose start pojun）"
