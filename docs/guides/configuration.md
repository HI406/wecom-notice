# 配置说明

wecom-notice 的配置分为两部分：启动时读取的**环境变量**（`.env` 或进程环境），以及登录后在后台「系统设置」中维护的**运行时设置**（保存在 SQLite 中）。验证码相关配置以数据库设置为优先，会覆盖环境变量。

## 环境变量

`.env.example` 包含最小可用模板。所有变量如下：

### 基础与安全

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SETUP_CODE` | 空（随机生成 12 位并打印到日志） | 首次访问 `/setup` 创建管理员时使用的一次性部署交接码。初始化完成后建议更换或留空并重启 |
| `APP_SECRET_KEY` | 空（自动读取或生成 `DATA_DIR/secret.key`，权限 `0600`） | 加密保存企业微信 Secret、回调 EncodingAESKey、Webhook 签名密钥、AI API Key 的根密钥。生产环境建议显式设置 32 字节以上随机值并离线备份；更换后已保存凭据需重新填写 |
| `PUBLIC_BASE_URL` | 空 | 站点对外根地址，例如 `https://wecom.example.com`（自动去掉末尾 `/`）。用于生成回调地址、推送地址、媒体签名链接，判定 HTTPS 与 CSRF 同源基准。强烈建议设置 |
| `LISTEN_ADDR` | `:8080` | HTTP 监听地址。Compose 中设为 `0.0.0.0:8080`，仅容器内暴露 |
| `DATA_DIR` | `./data`（Compose 中 `/app/data`） | 数据目录，存放 `wecom.db`、密钥文件、媒体文件；程序会自动创建（权限 `0700`） |
| `DEV_MODE` | `0` | 设为 `1`/`true`/`yes`/`on` 时跳过登录人机验证并开放 `POST /api/dev/simulate-callback` 回调模拟器。**仅限本地开发，生产必须为 0** |
| `WECOM_API_BASE` | `https://qyapi.weixin.qq.com` | 企业微信 API 基础地址，一般无需修改；测试时可指向模拟服务 |
| `TZ` | 由运行环境决定（Compose 中 `Asia/Shanghai`） | 定时发送、统计使用的时区；调度器默认按 `Asia/Shanghai` 执行 |

### 登录人机验证（阿里云 ESA AI 验证码）

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `ESA_CAPTCHA_PREFIX` | 空 | ESA 控制台「AI 验证码」配置页的身份标（公开配置，如 `esa-xxxxxxxx`） |
| `ESA_CAPTCHA_SCENE_ID` | 空 | ESA 规则列表中的场景 ID |
| `ESA_CAPTCHA_REGION` | `cn` | 验证码区域，`cn` 或 `sgp` |

后台「系统设置」中的 `captcha_enabled`、`captcha_prefix`、`captcha_scene_id`、`captcha_region` 会覆盖上述环境变量。`captcha_enabled` 默认为开启；关闭后登录页不再显示验证码，并会开放 `POST /api/public/login` 免验证码登录入口（仅建议内网或测试环境使用）。

### 媒体与保留期

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MEDIA_MAX_IMAGE_BYTES` | `2097152`（2 MB） | 入站/出站图片单张大小上限，允许范围 64 KB–10 MB |
| `MEDIA_MAX_FILE_BYTES` | `10485760`（10 MB） | 入站语音/视频/文件单文件大小上限，允许范围 64 KB–20 MB |
| `MEDIA_RETENTION_DAYS` | `0`（永久保留） | 媒体文件保留天数，到期后定时清理，消息记录保留并标记媒体已过期 |
| `MEDIA_STORAGE_MAX_MB` | `0`（不限制） | 媒体目录总容量上限（MB），达到上限后不再保存新入站媒体 |
| `MESSAGE_RETENTION_DAYS` | `0`（永久保留） | 消息记录保留天数 |
| `AUDIT_RETENTION_DAYS` | `0`（永久保留） | 审计日志保留天数 |

保留期清理由后台定时任务每天执行，也可在「系统设置 → 数据维护」或调用 `/api/admin/maintenance/cleanup`、`/api/admin/media/cleanup` 手动触发。

### 推送限流

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `PUSH_RATE_LIMIT_PER_MIN` | `120` | 每个 sendkey（及其所属机器人）与每个 IP 每分钟允许的推送请求数；`0` 关闭限流，上限 `100000` |
| `PUSH_RATE_BURST` | `30` | 令牌桶突发容量，≤0 回退为 30，上限 `1000` |

超过限制时推送接口返回 HTTP 429 与 `{"errcode":42901,"errmsg":"rate limit exceeded"}`。

### 构建参数（Dockerfile）

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `BASE_REGISTRY` | `docker.io/library` | 基础镜像仓库前缀，国内构建可改为 `docker.m.daocloud.io/library` |
| `GOPROXY` | `https://goproxy.cn,direct`（Dockerfile 默认）；CI 使用 `https://proxy.golang.org,direct` | Go 模块代理 |

## 后台系统设置

管理员登录后在「系统设置」页面维护，对应接口 `GET/PUT /api/admin/settings`：

| 设置项 | 说明 |
| --- | --- |
| 登录人机验证开关 | 关闭后开放免验证码登录，仅建议测试环境使用 |
| ESA 身份标 / 场景 ID / 区域 | 覆盖环境变量中的验证码配置，区域可选 `cn` 或 `sgp` |
| 服务器公网 IP | 用于在向导中提示加入企业微信「企业可信 IP」；可通过「自动探测」按钮调用 `/api/admin/detect-public-ip` 获取出口 IP 并保存 |

设置接口还会返回只读信息：`base_url`、`version`、`dev_mode`、`totp_enabled`、`message_retention_days`、`audit_retention_days`。

## 其他后台配置入口

- **AI 设置**（`/api/admin/ai/settings`）：OpenAI 兼容接口的 Base URL、模型、API Key（加密保存，仅返回是否已配置）、超时、最大输出 Token、每日调用上限，以及启用前必须勾选的知情同意；详见 [自动回复与 AI](auto-reply.md)。
- **自动回复设置**（`/api/admin/bots/{id}/auto-reply-settings`）：机器人级总开关、静默时段、每位发送者每小时最大回复数；详见 [自动回复与 AI](auto-reply.md)。
- **机器人配置**（`/api/admin/bots`）：企业微信 CorpID、AgentId、Secret、默认接收对象、回调 Token/EncodingAESKey、验证码提取开关等；详见 [企业微信应用配置](wecom-setup.md)。
- **出站 Webhook**（`/api/admin/webhook`）：转发地址、签名密钥、启用开关；详见 [API 与接入](api.md)。

## 环境变量与系统设置的优先级

- 验证码相关四项：数据库系统设置优先于环境变量；
- 其余环境变量（监听地址、数据目录、保留期、限流、媒体上限、`PUBLIC_BASE_URL`、`DEV_MODE`）只从环境读取，修改后需重启服务或重建容器生效；
- `docker compose up -d` 不会自动读取 `.env` 的新值到已创建容器，修改 `.env` 后需要执行 `docker compose up -d` 重新创建容器（或 `docker compose restart` 在环境未变时不够）。
