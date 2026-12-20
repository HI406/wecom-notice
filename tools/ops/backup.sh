#!/usr/bin/env bash
# 功能：备份 wecom-notice 的运行配置与数据（.env 与 data/），备份前短暂停止服务以保证 SQLite 数据一致性。
# 参数：无命令行参数；可通过环境变量 BACKUP_DIR（备份目录，默认 ~/backups/wecom-notice）、KEEP_DAYS（保留天数，默认 14，0 表示不清理）调整。
# 返回值：成功退出码 0 并输出备份文件路径；失败退出码非 0 并输出错误；无论成功失败都会尝试恢复启动容器。
# 依赖：docker compose（v2 插件）或 docker-compose（v1）、docker cp、GNU tar、gzip。
# 说明：容器以 100:101 运行且 data/ 仅该用户可读，普通 SSH 用户不能直接 tar；本脚本用 docker cp 只读快照，再在归档中保留 data/ 的 100:101 属主。
set -euo pipefail
umask 077

# 定位项目根目录（脚本位于 tools/ops/ 下）。
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/../.." && pwd)"
BACKUP_DIR="${BACKUP_DIR:-${HOME:-/root}/backups/wecom-notice}"
KEEP_DAYS="${KEEP_DAYS:-14}"
SERVICE_NAME="wecom-notice"
DATA_UID=100
DATA_GID=101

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
BACKUP_DIR="$(cd "${BACKUP_DIR}" && pwd)"
chmod 700 "${BACKUP_DIR}" 2>/dev/null || true

STOPPED=0
TMP_DIR=""
PART_FILE=""

# 启动容器并更新状态。
start_service() {
  log "重新启动 ${SERVICE_NAME} 容器..."
  if (cd "${PROJECT_DIR}" && "${COMPOSE_CMD[@]}" start "${SERVICE_NAME}" >/dev/null 2>&1); then
    STOPPED=0
    log "容器已恢复运行"
    return 0
  fi
  return 1
}

# 清理暂存文件；任何退出路径都尽量恢复服务并保留原始退出码。
cleanup() {
  rc=$?
  trap - EXIT
  set +e
  if [ -n "${PART_FILE}" ]; then
    rm -f -- "${PART_FILE}"
  fi
  if [ -n "${TMP_DIR}" ] && [ -d "${TMP_DIR}" ]; then
    rm -rf -- "${TMP_DIR}"
  fi
  if [ "${STOPPED}" -eq 1 ]; then
    if ! start_service; then
      log "错误：容器自动恢复失败，请手动执行 docker compose up -d"
      if [ "${rc}" -eq 0 ]; then
        rc=1
      fi
    fi
  fi
  exit "${rc}"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

log "停止 ${SERVICE_NAME} 容器以冻结数据库写入..."
if ! (cd "${PROJECT_DIR}" && "${COMPOSE_CMD[@]}" stop "${SERVICE_NAME}" >/dev/null); then
  log "错误：停止容器失败"
  exit 1
fi
STOPPED=1

STAMP="$(date '+%Y%m%d-%H%M%S')"
BACKUP_FILE="${BACKUP_DIR}/wecom-notice-backup-${STAMP}.tar.gz"
PART_FILE="${BACKUP_DIR}/.wecom-notice-backup-${STAMP}.tar.gz.part.$$"
TMP_DIR="$(mktemp -d "${BACKUP_DIR}/.wecom-notice-stage.XXXXXX")"
log "创建一致性快照（配置与数据）..."
# 普通用户仅复制自己的 .env；data 由 Docker 守护进程从已停止容器的绑定挂载只读复制到私有暂存目录。
cp -p -- "${PROJECT_DIR}/.env" "${TMP_DIR}/.env"
if ! docker cp "${SERVICE_NAME}:/app/data/." "${TMP_DIR}/data"; then
  log "错误：读取容器数据失败"
  exit 1
fi
if [ ! -f "${TMP_DIR}/data/wecom.db" ]; then
  log "错误：快照中缺少数据库文件"
  exit 1
fi

# 先写无压缩 tar，再流式 gzip 到同目录的隐藏临时文件；全部校验后才原子重命名为正式备份。
# docker cp 产出的宿主文件属主是当前 SSH 用户，归档时显式写入容器数据的运行时属主 100:101，便于按原权限恢复。
tar --owner="$(id -u)" --group="$(id -g)" -cf "${TMP_DIR}/payload.tar" -C "${TMP_DIR}" .env
tar --owner="${DATA_UID}" --group="${DATA_GID}" -rf "${TMP_DIR}/payload.tar" -C "${TMP_DIR}" data
gzip -n -c "${TMP_DIR}/payload.tar" > "${PART_FILE}"
if ! tar -tzf "${PART_FILE}" >/dev/null; then
  log "错误：备份归档完整性校验失败"
  exit 1
fi
chmod 600 "${PART_FILE}"
mv -f -- "${PART_FILE}" "${BACKUP_FILE}"
PART_FILE=""

if ! start_service; then
  log "错误：备份已生成但服务未能恢复启动，请立即检查"
  exit 1
fi

# 按保留天数清理旧备份（默认保留 14 天，KEEP_DAYS=0 表示不清理）。
if [ "${KEEP_DAYS}" -gt 0 ]; then
  find "${BACKUP_DIR}" -maxdepth 1 -type f -name 'wecom-notice-backup-*.tar.gz' -mtime "+${KEEP_DAYS}" -print -delete || true
fi

log "备份完成：${BACKUP_FILE}（大小 $(du -h "${BACKUP_FILE}" | cut -f1)）"
