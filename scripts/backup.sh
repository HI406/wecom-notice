#!/usr/bin/env bash
# 功能：备份 wecom-notice 的运行配置与数据（.env 与 data/），备份前短暂停止服务以保证 SQLite 数据一致性。
# 参数：无命令行参数；可通过环境变量 BACKUP_DIR（备份目录，默认 项目目录/backups）、KEEP_DAYS（保留天数，默认 14，0 表示不清理）调整。
# 返回值：成功退出码 0 并输出备份文件路径；失败退出码非 0 并输出错误；无论成功失败都会尝试恢复启动容器。
# 依赖：docker compose（v2 插件）或 docker-compose（v1）、tar、gzip。
set -euo pipefail

# 定位项目根目录（脚本位于 scripts/ 下）。
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
BACKUP_DIR="${BACKUP_DIR:-${PROJECT_DIR}/backups}"
KEEP_DAYS="${KEEP_DAYS:-14}"
SERVICE_NAME="wecom-notice"

# 日志输出辅助函数。
# 参数：$1 为日志文本。
# 返回值：无。
log() {
  printf '[%s] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$1"
}

# 选择 docker compose 命令。
# 参数：无。
# 返回值：无；设置全局数组 COMPOSE_CMD。
COMPOSE_CMD=()
if docker compose version >/dev/null 2>&1; then
  COMPOSE_CMD=(docker compose)
elif command -v docker-compose >/dev/null 2>&1; then
  COMPOSE_CMD=(docker-compose)
else
  log "错误：未找到 docker compose 或 docker-compose 命令"
  exit 1
fi

if [ ! -f "${PROJECT_DIR}/.env" ]; then
  log "错误：未找到 ${PROJECT_DIR}/.env"
  exit 1
fi
if [ ! -d "${PROJECT_DIR}/data" ]; then
  log "错误：未找到 ${PROJECT_DIR}/data 目录"
  exit 1
fi

mkdir -p "${BACKUP_DIR}"
chmod 700 "${BACKUP_DIR}" 2>/dev/null || true

STOPPED=0
# 确保异常退出时也能重新启动服务。
# 参数：无。
# 返回值：无。
restart_service() {
  if [ "${STOPPED}" -eq 1 ]; then
    log "恢复启动 ${SERVICE_NAME} 容器..."
    if (cd "${PROJECT_DIR}" && "${COMPOSE_CMD[@]}" start "${SERVICE_NAME}" >/dev/null 2>&1); then
      STOPPED=0
      log "容器已恢复运行"
    else
      log "警告：容器自动恢复失败，请手动执行 docker compose up -d"
    fi
  fi
}
trap restart_service EXIT

log "停止 ${SERVICE_NAME} 容器以冻结数据库写入..."
(cd "${PROJECT_DIR}" && "${COMPOSE_CMD[@]}" stop "${SERVICE_NAME}" >/dev/null)
STOPPED=1

STAMP="$(date '+%Y%m%d-%H%M%S')"
BACKUP_FILE="${BACKUP_DIR}/wecom-notice-backup-${STAMP}.tar.gz"
log "打包配置与数据到 ${BACKUP_FILE} ..."
if ! tar -czf "${BACKUP_FILE}" -C "${PROJECT_DIR}" .env data; then
  log "错误：打包失败"
  rm -f "${BACKUP_FILE}"
  exit 1
fi
chmod 600 "${BACKUP_FILE}"

log "重新启动 ${SERVICE_NAME} 容器..."
(cd "${PROJECT_DIR}" && "${COMPOSE_CMD[@]}" start "${SERVICE_NAME}" >/dev/null)
STOPPED=0

# 按保留天数清理旧备份（默认保留 14 天，KEEP_DAYS=0 表示不清理）。
if [ "${KEEP_DAYS}" -gt 0 ]; then
  find "${BACKUP_DIR}" -maxdepth 1 -type f -name 'wecom-notice-backup-*.tar.gz' -mtime "+${KEEP_DAYS}" -print -delete || true
fi

log "备份完成：${BACKUP_FILE}（大小 $(du -h "${BACKUP_FILE}" | cut -f1)）"
