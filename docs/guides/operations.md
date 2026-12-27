# 运维指南

本指南覆盖 wecom-notice 的日常巡检、备份恢复、配置迁移、会话与审计管理、数据清理和升级。首次部署请先阅读 [部署指南](deployment.md)。

## 日常巡检

| 检查项 | 方式 |
| --- | --- |
| 服务存活 | `curl -fsS http://127.0.0.1:18080/healthz`，返回 `{"status":"ok","version":"3.8.0"}` |
| 容器状态 | `docker compose ps`、`docker compose logs -f --tail=200 wecom-notice` |
| 全面自检 | 后台「系统设置 → 诊断」或 `GET /api/admin/diagnostics` |
| 登录会话 | 后台会话列表或 `GET /api/admin/sessions` |
| 审计日志 | 后台「审计日志」或 `GET /api/admin/audit` |
| 媒体占用 | 后台存储治理卡片或 `GET /api/admin/media/storage` |

服务日志为 JSON 结构化输出到 stdout，由 Docker 日志驱动收集。日志不会打印 API Key、Token、sendkey 明文与消息正文。

### 一键诊断项

`GET /api/admin/diagnostics` 返回逐项结果（`ok` / `warn` / `error`）与汇总，包括：

- SQLite 连接与数据结构版本；
- 媒体目录可写性、媒体存储占用与容量上限（达到 `MEDIA_STORAGE_MAX_MB` 的 90% 及以上会告警）；
- ESA 人机验证是否在后台被关闭（关闭时告警）；
- 定时发送调度器状态；
- 入站 / 出站消息队列长度与丢弃计数；
- 7 天内过期的 API Token；
- `APP_SECRET_KEY` 长度与随机性检查；
- 机器人配置完整性与回调验证状态。

## 备份与恢复

### 备份范围

需要备份的内容：

- `.env`（含 `APP_SECRET_KEY`、`SETUP_CODE`、ESA 验证码配置等）；
- `data/` 目录（`wecom.db` SQLite 数据库、`secret.key`（若未设置 `APP_SECRET_KEY`）以及媒体文件）；
- 如自行修改过 `docker-compose.yml` 或反向代理配置，也一并备份。

> `APP_SECRET_KEY` 用于加密机器人凭据、API Token 哈希以外的敏感配置与 AI Key。丢失或更换后，已保存的凭据与 API Key 将无法解密，需要重新填写。

### 使用备份脚本

 仓库提供 [tools/ops/backup.sh](../../tools/ops/backup.sh)，在项目根目录（与 `docker-compose.yml`、`.env`、`data/` 同级）执行：

```bash
./tools/ops/backup.sh
```

脚本行为：

1. 短暂停止 `wecom-notice` 容器，冻结 SQLite 写入；
2. 复制 `.env`，通过 `docker cp` 只读复制容器内 `/app/data`（归档内保留 `100:101` 属主，与容器运行用户一致）；
3. 校验归档完整性后原子生成 `wecom-notice-backup-YYYYMMDD-HHMMSS.tar.gz`，权限 `600`；
4. 无论成功失败都尝试重新启动容器；
5. 删除超过保留天数的旧备份。

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `BACKUP_DIR` | `~/backups/wecom-notice` | 备份输出目录，权限自动设为 `700` |
| `KEEP_DAYS` | `14` | 备份保留天数，`0` 表示不清理 |

示例：指定备份目录并保留 30 天：

```bash
BACKUP_DIR=/srv/backups/wecom-notice KEEP_DAYS=30 ./tools/ops/backup.sh
```

依赖：`docker compose`（v2 插件）或 `docker-compose`（v1）、`docker cp`、GNU tar、gzip。建议加入 crontab 每日执行：

```cron
0 3 * * * cd /opt/wecom-notice && BACKUP_DIR=/srv/backups/wecom-notice ./tools/ops/backup.sh >> /var/log/wecom-notice-backup.log 2>&1
```

### 恢复步骤

```bash
# 1. 停止服务
docker compose stop wecom-notice

# 2. 解压备份到临时目录
mkdir -p /tmp/wn-restore && tar -xzf wecom-notice-backup-YYYYMMDD-HHMMSS.tar.gz -C /tmp/wn-restore

# 3. 替换配置与数据（先保留当前数据以便回退）
mv data data.before-restore
cp -a /tmp/wn-restore/data ./data
cp -a /tmp/wn-restore/.env ./.env

# 4. 启动并验证
docker compose start wecom-notice
curl -fsS http://127.0.0.1:18080/healthz
```

注意：

- 归档内 `data/` 文件属主为 `100:101`，如使用非 root 用户解压请用 `sudo tar` 或恢复后执行 `chown -R 100:101 data`；
 - 恢复的数据库应来自同一或更早版本，跨版本升级请先看 [CHANGELOG](../../CHANGELOG.md)；
- 备份包包含明文 `.env` 与数据库，请妥善保管，不要提交到 Git 或发送到公开渠道。

## 加密配置导出与导入

用于在不同实例间迁移机器人、规则与系统设置（不含消息与媒体）。

### 导出

后台「系统设置 → 导入导出」或 `POST /api/admin/config/export`，请求体指定导出密码（至少 8 位）。

- 导出文件格式为 `wecom-notice-export`，当前版本 `v4`（兼容导入 `v1`/`v2`/`v3`）。
- 加密方式：`scrypt(N=32768, r=8, p=1)` 派生 32 字节密钥 + `AES-256-GCM`，AAD 为 `wecom-notice-export:vN`；信封字段：`format`、`version`、`exported_at`、`kdf`、`salt`、`cipher`、`nonce`、`ciphertext`。
- 导出内容：
  - 机器人配置（含 CorpID / AgentId / Secret 等凭据，由导出密码保护）；
  - 每个机器人的出站 Webhook 配置；
  - 关键词与自动回复规则（含规则级 AI 配置）；
  - 额外推送令牌 sendkey（仅哈希，不可还原为明文）；
  - 自动回复设置、定时发送任务；
  - 只读 API Token（仅哈希与过期时间）；
  - 系统设置与 AI 非敏感设置。
- **不包含**：用户账号、消息记录、媒体文件、AI API Key。导入后 AI Key 需要重新填写。

### 导入

1. `POST /api/admin/config/import/preview`：上传导出文件与导出密码，返回将新增/覆盖的条目预览，不写入数据库；
2. `POST /api/admin/config/import`：确认后应用。

导入前建议先导出当前配置或完成整库备份。

## 登录会话管理

- 会话 Cookie 名为 `wn_session`，有效期 12 小时，`HttpOnly`、`SameSite=Lax`，HTTPS 下带 `Secure`。
- 管理员可查看当前所有未过期会话（`GET /api/admin/sessions`），列表标记当前会话；
- `DELETE /api/admin/sessions/{prefix}` 踢出指定会话，`prefix` 为会话 ID（Token 哈希）前 12 位十六进制；
- 不能踢出当前正在使用的会话，请直接退出登录；
- 修改密码会踢出其他会话；管理员可在用户管理中重置用户两步验证或强制其下线。

## 审计日志

后台敏感操作（登录、初始化、修改配置、机器人变更、清理、导出导入等）都会写入审计日志，记录时间、操作者、动作、详情与客户端 IP。

- 查询：`GET /api/admin/audit`，支持 `q`（关键词）、`actor`（操作者）、`action`（动作）、`from` / `to`（日期）、`page`、`size`（默认 50，最大 200）；
- 导出：`GET /api/admin/audit/export`，参数同上，输出 UTF-8 BOM 的 CSV（时间、操作者、动作、详情、IP），最多 10000 条，并做公式注入防护；
- 保留期：设置 `AUDIT_RETENTION_DAYS` 后每天自动清理过期审计，`0` 表示不清理。

## 数据保留与清理

以下环境变量控制自动清理（均默认 `0`，表示不自动清理）：

| 环境变量 | 说明 |
| --- | --- |
| `MESSAGE_RETENTION_DAYS` | 消息保留天数，过期消息及其关联媒体、定时任务执行记录一并清理 |
| `MEDIA_RETENTION_DAYS` | 媒体保留天数，过期媒体记录与无引用文件会被回收 |
| `AUDIT_RETENTION_DAYS` | 审计日志保留天数 |

调度器每 24 小时执行一次自动清理。也可手动触发（仅管理员）：

| 接口 | 说明 |
| --- | --- |
| `POST /api/admin/maintenance/cleanup` | 清理消息、关联媒体与定时任务执行记录；JSON 可选 `days`（1–3650，未传时用 `MESSAGE_RETENTION_DAYS`），必须带 `confirm=true` |
| `GET /api/admin/media/storage` | 查看媒体目录磁盘占用、数据库记录摘要与容量限制 |
| `POST /api/admin/media/cleanup` | 清理过期媒体记录与无引用文件；JSON 可选 `days`（1–3650，未传时用 `MEDIA_RETENTION_DAYS`） |

### 媒体存储治理

- `MEDIA_STORAGE_MAX_MB`：媒体目录总容量上限（MB）。达到上限后不再保存新入站媒体，已有消息仍会转发但媒体不可下载。
- `MEDIA_MAX_IMAGE_BYTES` / `MEDIA_MAX_FILE_BYTES`：单张图片 / 单个文件大小上限。
- 清理按物理文件引用计数回收，多个消息共享同一媒体文件时不会误删。
- 媒体清理后消息的 `media.available` 变为 `false`，消息本身仍保留。

## 升级

使用官方镜像时：

```bash
# 1. 先备份
./tools/ops/backup.sh

# 2. 拉取新镜像并重建容器
docker compose pull wecom-notice
docker compose up -d wecom-notice

# 3. 检查
docker compose ps
curl -fsS http://127.0.0.1:18080/healthz
docker compose logs --tail=100 wecom-notice
```

- 镜像由 GitHub Actions 在 `main` 分支与 `v*` 标签推送时构建，支持 `linux/amd64` 与 `linux/arm64`，标签包括 `latest`、短提交 SHA 与版本号；生产环境建议固定版本标签而不是 `latest`。
 - 升级前阅读 [CHANGELOG](../../CHANGELOG.md)；数据库结构迁移在启动时自动执行。
- 源码部署：拉取新代码后重新 `go build`（或 `docker compose build`），并重新执行前端构建（如修改了 `web/static`）。
- 回滚时恢复升级前备份的 `data/` 与 `.env`，并切回旧镜像标签。

## 定时发送调度器

定时任务由内置调度器执行，时区默认 `Asia/Shanghai`（数据库缺少时区配置时回退固定东八区）。`once` 类型任务若超过宽限时间仍未执行，会被标记为失败/跳过并记录原因。可在后台查看运行记录与最近一次执行状态，或调用 `POST /api/admin/schedules/{id}/run` 立即执行一次。

## 安全运维清单

- [ ] 仅监听回环地址或置于 HTTPS 反向代理之后，不直接暴露 8080 到公网；
- [ ] 设置 `APP_SECRET_KEY`（至少 32 字符随机串）并妥善备份；
- [ ] 完成 `/setup` 后确认 `SETUP_CODE` 不再出现在日志中，必要时删除环境变量；
- [ ] 正式环境保持后台 ESA 人机验证开启；
- [ ] 定期备份并验证可恢复；备份目录权限 `700`、备份文件权限 `600`；
- [ ] 为只读 API Token 设置最小权限范围（绑定机器人）与过期时间，定期清理 7 天内过期的 Token；
- [ ] 定期查看诊断结果、审计日志与媒体存储占用；
 - [ ] 关注 [CHANGELOG](../../CHANGELOG.md) 与 GitHub Security Advisories，及时升级；
 - [ ] 漏洞报告请按 [SECURITY.md](../../SECURITY.md) 私密提交，不要公开建 Issue。
