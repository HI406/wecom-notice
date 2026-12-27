# 部署指南

本文介绍如何把 wecom-notice 部署到一台可被公网访问的 Linux 服务器。推荐使用 Docker Compose 配合 Nginx 或 Caddy 反向代理提供 HTTPS。

## 部署前准备

- 一台安装 Docker Engine 与 Docker Compose v2 的 Linux 服务器；
- 一个解析到该服务器的域名（例如 `wecom.example.com`）与对应的 HTTPS 证书；
- 一个企业微信自建应用，参见 [企业微信应用配置](wecom-setup.md)；
- 服务器的公网出口 IP，需要加入企业微信应用的「企业可信 IP」。

## 使用 Docker Compose 部署

```bash
git clone https://github.com/HI406/wecom-notice.git
cd wecom-notice
cp .env.example .env
```

编辑 `.env`，至少修改以下配置（完整说明见 [配置说明](configuration.md)）：

```dotenv
# 首次初始化管理员使用的一次性部署交接码
SETUP_CODE=change-me-to-a-random-setup-code
# 根密钥：用于加密保存企业微信 Secret、回调 EncodingAESKey、转发签名密钥
APP_SECRET_KEY=change-me-to-a-long-random-secret
# 站点对外访问根地址
PUBLIC_BASE_URL=https://wecom.example.com
# 阿里云 ESA AI 验证码（公开配置，非密钥）
ESA_CAPTCHA_PREFIX=esa-xxxxxxxx
ESA_CAPTCHA_SCENE_ID=xxxxxxxx
ESA_CAPTCHA_REGION=cn
```

`APP_SECRET_KEY` 可用 `openssl rand -hex 32` 生成；`SETUP_CODE` 建议使用随机字符串。**部署后不要随意更换 `APP_SECRET_KEY`**，否则已保存的企业微信凭据、回调密钥与 Webhook 签名密钥将无法解密。

启动服务：

```bash
docker compose up -d
docker compose logs -f wecom-notice
```

如果未设置 `SETUP_CODE`，程序会随机生成一个并在启动日志中打印一次。

## 初始化管理员

服务启动后，访问 `https://wecom.example.com/setup`（或本机 `http://127.0.0.1:18080/setup`），输入 `SETUP_CODE` 创建首个管理员账号。初始化完成后 `SETUP_CODE` 不再用于创建管理员。

登录地址为 `/signin`。首次登录后建议：

1. 在「设置 → 安全」中开启两步验证（TOTP），并妥善保存恢复码；
2. 按 [企业微信应用配置](wecom-setup.md) 填写应用凭据并完成回调验证；
3. 删除或更换 `.env` 中的 `SETUP_CODE` 并重启服务。

## 端口、卷与健康检查

`docker-compose.yml` 的默认约定：

| 项目 | 默认值 | 说明 |
| --- | --- | --- |
| 镜像 | `ghcr.io/hi406/wecom-notice:latest` | GitHub Actions 自动构建，`pull_policy: always` |
| 端口映射 | `127.0.0.1:18080:8080` | 仅监听宿主机回环地址，由反向代理转发 |
| 数据卷 | `./data:/app/data` | SQLite 数据库、密钥文件、媒体文件 |
| 环境文件 | `.env` | 通过 `env_file` 注入 |
| 时区 | `TZ=Asia/Shanghai` | 定时发送与统计按该时区 |
| 健康检查 | `wget -q -O - http://127.0.0.1:8080/healthz` | 每 30 秒，失败 3 次标记不健康 |

`/healthz` 返回 `{"status":"ok","version":"3.8.0"}`。

## 反向代理与 HTTPS

### Nginx 示例

```nginx
server {
    listen 80;
    server_name wecom.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    http2 on;
    server_name wecom.example.com;

    ssl_certificate     /etc/nginx/ssl/wecom.example.com.pem;
    ssl_certificate_key /etc/nginx/ssl/wecom.example.com.key;

    # 允许上传 base64 图片与回调消息体
    client_max_body_size 32m;

    location / {
        proxy_pass http://127.0.0.1:18080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        # 由 Nginx 无条件写入真实客户端 IP；清空客户端可能伪造的 CDN 头
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header Ali-Real-Client-IP "";
        proxy_read_timeout 75s;
    }
}
```

### Caddy 示例

```caddyfile
wecom.example.com {
    reverse_proxy 127.0.0.1:18080
}
```

Caddy 会自动申请证书并传递 `X-Forwarded-For` / `X-Forwarded-Proto`；`X-Real-IP` 需要按实际部署确认或依赖 `PUBLIC_BASE_URL`。

### 关于客户端 IP 与 HTTPS 判定

- 程序优先使用 `PUBLIC_BASE_URL` 生成回调地址、推送地址与媒体签名链接；当 `PUBLIC_BASE_URL` 为 `https://` 时，会话 Cookie 会带 `Secure` 标记；
- 只有直连对端是本机或内网反向代理时，程序才读取 `Ali-Real-Client-IP` 或 `X-Real-IP`（取第一个合法单值 IP）；公网直连请求不会采信这些头；
- 若前置了阿里云 ESA 或其他 CDN，请确认边缘会覆盖写入 `Ali-Real-Client-IP`，并在回源配置中传递；否则请让 Nginx 无条件写入 `X-Real-IP` 并清空 `Ali-Real-Client-IP`。

## 验证部署

1. 访问 `/signin`，确认页面、主题与登录人机验证正常；
2. 运行匿名只读冒烟（在版本匹配的本地仓库根目录执行）：

   ```bash
   WECOM_SMOKE_BASE_URL=https://wecom.example.com node tools/smoke/smoke.mjs
   ```

   冒烟会检查健康检查、验证码策略、登录页资源哈希一致性与 PWA 清单，详见 [tools/README.md](../../tools/README.md)；
3. 登录后在「系统设置 → 诊断」查看各项检查是否正常。

## 升级

```bash
# 1. 升级前备份（见运维指南）
bash tools/ops/backup.sh
# 2. 拉取新镜像并重建容器
docker compose pull
docker compose up -d
# 3. 确认健康状态
docker compose ps
docker compose logs --tail=100 wecom-notice
```

数据库结构升级在程序启动时自动完成；升级前请阅读 [CHANGELOG.md](../../CHANGELOG.md) 中的版本说明。

## 备份与恢复

仓库提供 `tools/ops/backup.sh`（Linux、Docker Compose 布局）：

```bash
bash tools/ops/backup.sh
# 可选：自定义备份目录与保留天数
BACKUP_DIR=~/backups/wecom-notice KEEP_DAYS=14 bash tools/ops/backup.sh
```

脚本会短暂暂停 `wecom-notice` 服务，冻结 SQLite 后打包 `.env` 与 `data/`，完成后自动恢复服务，备份文件权限为 `600`。备份包含明文 `.env`、应用凭据、数据库与消息媒体，请妥善保管。

恢复步骤与更多运维操作见 [运维指南](operations.md)。

## 不使用 Docker 的运行方式

也可以用源码构建后直接运行二进制，或用 systemd 托管：

```bash
go build -o wecom-notice .
SETUP_CODE=change-me APP_SECRET_KEY=$(openssl rand -hex 32) \
  LISTEN_ADDR=127.0.0.1:8080 DATA_DIR=/var/lib/wecom-notice ./wecom-notice
```

此时 `.env` 不会被自动读取，需要由 systemd `EnvironmentFile=` 或 shell 注入环境变量；`tools/ops/backup.sh` 仅适用于 Docker Compose 布局，其他方式请自行安排 SQLite 一致性备份。

## 部署安全检查清单

- [ ] 应用端口只监听回环地址，公网只开放 443；
- [ ] `PUBLIC_BASE_URL` 为 HTTPS 域名，反向代理正确传递 `Host` 与 `X-Forwarded-Proto`；
- [ ] `APP_SECRET_KEY` 为强随机值并已离线备份；
- [ ] `DEV_MODE=0`；
- [ ] 已配置登录人机验证，管理员已开启 TOTP；
- [ ] `.env`、`data/` 与备份目录权限受控，未提交到 Git；
- [ ] 已设置定时备份并演练过恢复。
