#!/usr/bin/env bash
# backup.sh — Pojun 备份：PostgreSQL + 应用数据目录 + 配置/密钥，带 sha256 自检。
#
# 覆盖面（工程审查 PJ-002/PJ-003 整改）：
#   1. PostgreSQL 全库 dump（gzip；管道失败经 pipefail 透传，库名从参数/DSN 取，不写死）
#   2. 数据目录全部一级子目录（traffic/tasks/sessions/uploads/...）逐个打包
#   3. 配置与密钥：config.json、jwt.key（jwt.key 丢失 = 全部会话令牌失效）
#   4. 产物清单 SHA256SUMS + 立即回读自检；任一步失败 → 非零退出，调用方（升级流程）应中止
#
# 用法：
#   scripts/backup.sh --dsn 'postgres://pojun:PW@127.0.0.1:5432/pojun?sslmode=disable'
#   POJUN_PG_DSN=... scripts/backup.sh
#   sudo -n -u postgres pg_dump 场景： scripts/backup.sh --as-postgres pojun --data-dir /opt/pojun/data
#
# 常用参数：
#   --out DIR        备份根目录（默认 /var/backups/pojun）
#   --data-dir DIR   应用数据目录（默认 /opt/pojun/data）
#   --config-dir DIR 配置目录，含 config.json/jwt.key（默认 /opt/pojun）
#   --dsn DSN        libpq 连接串（优先级：--dsn > $POJUN_PG_DSN > --as-postgres）
#   --as-postgres DB 用 `sudo -n -u postgres pg_dump DB`（peer 认证场景），DB=库名
#   --docker-exec NAME 容器路径：pg_dump 经 `docker exec NAME` 执行（Docker 部署形态，
#                      宿主机没有 pg_dump 客户端时；配 --db/--db-user）
#   --db NAME          容器路径下的库名（默认 pojun）
#   --db-user NAME     容器路径下的数据库用户（默认 pojun）
#   --keep N         保留最近 N 份，超出的删除（默认 0=全部保留）
set -euo pipefail

OUT=/var/backups/pojun
DATA_DIR=/opt/pojun/data
CONFIG_DIR=/opt/pojun
DSN="${POJUN_PG_DSN:-}"
AS_POSTGRES_DB=""
DOCKER_EXEC=""
DOCKER_DB="pojun"
DOCKER_DB_USER="pojun"
KEEP=0

die() { echo "[backup] 错误：$*" >&2; exit 1; }
log() { echo "[backup] $*"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --data-dir) DATA_DIR="$2"; shift 2 ;;
    --config-dir) CONFIG_DIR="$2"; shift 2 ;;
    --dsn) DSN="$2"; shift 2 ;;
    --as-postgres) AS_POSTGRES_DB="$2"; shift 2 ;;
    --docker-exec) DOCKER_EXEC="$2"; shift 2 ;;
    --db) DOCKER_DB="$2"; shift 2 ;;
    --db-user) DOCKER_DB_USER="$2"; shift 2 ;;
    --keep) KEEP="$2"; shift 2 ;;
    *) die "未知参数：$1" ;;
  esac
done

if [[ -z "$DSN" && -z "$AS_POSTGRES_DB" && -z "$DOCKER_EXEC" ]]; then
  die "未提供数据库连接：用 --dsn/POJUN_PG_DSN、--as-postgres <库名>（peer 认证）或 --docker-exec <容器>（Docker 形态）"
fi

TS=$(date +%Y%m%d-%H%M%S)
BK="$OUT/backup-$TS"
mkdir -p "$BK"
trap 'echo "[backup] 失败于第 ${LINENO} 行，备份目录（不完整）：$BK" >&2' ERR

# ---- 1) PostgreSQL dump ------------------------------------------------------
# pipefail 保证「pg_dump 半途失败但 gzip 正常收尾」不会伪装成成功（PJ-003）。
dump_db() {
  if [[ -n "$DOCKER_EXEC" ]]; then
    # Docker 形态：pg_dump 在容器内执行，stdout 流回宿主机压缩——产物仍落在宿主。
    docker exec "$DOCKER_EXEC" pg_dump -U "$DOCKER_DB_USER" -d "$DOCKER_DB" | gzip -1 > "$BK/db.sql.gz"
  elif [[ -n "$DSN" ]]; then
    pg_dump "$DSN" | gzip -1 > "$BK/db.sql.gz"
  else
    sudo -n -u postgres pg_dump "$AS_POSTGRES_DB" | gzip -1 > "$BK/db.sql.gz"
  fi
}
log "导出数据库..."
dump_db
# 完整性：dump 必须非空且含 schema——纯字节数校验挡得住「空库/连接失败写出 0 字节」。
[[ -s "$BK/db.sql.gz" ]] || die "db.sql.gz 为空（pg_dump 失败？）"
TABLES=$(zcat "$BK/db.sql.gz" | grep -c '^CREATE TABLE' || true)
[[ "${TABLES:-0}" -ge 1 ]] || die "dump 中没有 CREATE TABLE（导出了空库？）"
log "数据库导出 OK（${TABLES} 张表）"

# ---- 2) 数据目录（全部一级子目录逐个打包）------------------------------------
if [[ -d "$DATA_DIR" ]]; then
  log "打包数据目录 $DATA_DIR ..."
  # pigz -p2 -1：多线程但限内存（历史实测 3.3G 单包 -p8 会被 OOM 杀）；无 pigz 退回 gzip。
  TAR_COMP=(gzip -1)
  command -v pigz >/dev/null 2>&1 && TAR_COMP=(pigz -p 2 -1)
  shopt -s nullglob
  for sub in "$DATA_DIR"/*/; do
    name=$(basename "$sub")
    tar --use-compress-program="$(echo "${TAR_COMP[@]}")" -cf "$BK/data-${name}.tar.gz" -C "$DATA_DIR" "$name"
    log "  data-${name}.tar.gz：$(tar -tzf "$BK/data-${name}.tar.gz" | wc -l) 条目"
  done
  shopt -u nullglob
else
  log "警告：数据目录 $DATA_DIR 不存在，跳过（仅备份了数据库）"
fi

# ---- 3) 配置与密钥 -----------------------------------------------------------
for f in config.json jwt.key; do
  [[ -f "$CONFIG_DIR/$f" ]] && cp -p "$CONFIG_DIR/$f" "$BK/$f" && log "已备份 $f"
done
# 提示：备份里含 config.json（可能含数据库口令）与 jwt.key（会话签名密钥），
# 目录权限收紧；如需外传备份，先移除这两件或对备份目录整体加密。
chmod 700 "$BK" 2>/dev/null || true

# ---- 4) 校验清单 + 立即自检 ---------------------------------------------------
( cd "$BK" && sha256sum ./* > SHA256SUMS )
( cd "$BK" && sha256sum -c SHA256SUMS --quiet ) || die "sha256 自检失败（磁盘/写入异常）"
log "SHA256SUMS 生成并回读自检通过"

# ---- 5) 保留策略 -------------------------------------------------------------
if [[ "$KEEP" -gt 0 ]]; then
  # 逐份删除最旧的，保留最近 KEEP 份（按目录名排序即时间序）。
  ls -1d "$OUT"/backup-* 2>/dev/null | sort | head -n "-$KEEP" | while read -r old; do
    rm -rf "$old" && log "清理旧备份：$old"
  done
fi

log "备份完成：$BK"
exit 0
