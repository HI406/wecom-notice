# 架构设计

本文档说明 wecom-notice v3.8.x 的整体架构、模块职责、消息流转、数据模型与安全设计。部署与使用说明见 [文档目录](../README.md)。

## 设计目标

- **单二进制、零外部依赖**：Go 编译为静态二进制，SQLite 使用纯 Go 驱动 `modernc.org/sqlite`，前端资源通过 `go:embed` 内嵌，部署只需要一个容器和挂载的数据目录。
- **兼容与统一**：同时提供兼容 WeComchan 的简单推送接口与结构化 v1 JSON 接口，支持多机器人、多消息类型。
- **可审计、可运维**：所有敏感操作写审计日志；提供诊断、备份、加密配置导出导入、保留期清理等运维能力。
- **安全默认**：凭据加密存储，管理接口具备会话、CSRF、限流与角色控制；登录默认启用 ESA 人机验证。

## 总体架构

```text
                 ┌─────────────────────────────────────────────┐
  企业微信回调 ──▶│  internal/httpapi  (HTTP 路由 / 中间件)       │
  推送客户端  ──▶│   /{route}  /api/v1/*  /api/admin/*  /api/*  │
  浏览器后台  ──▶│   会话认证、CSRF、角色、限流、审计            │
                 └───────────────┬─────────────────────────────┘
                                 │ 入队
                                 ▼
                 ┌─────────────────────────────────────────────┐
                 │  internal/pipeline  (入站处理流水线)          │
                 │  存档 → 媒体下载 → 自动回复/AI → Webhook 转发  │
                 └───┬──────────┬───────────┬──────────┬───────┘
                     ▼          ▼           ▼          ▼
              store(SQLite)  media/      wecom/      webhook/
                           (媒体文件)  (企业微信 API) (出站投递+重试)
                                 ▲
              internal/ai ───────┘   internal/schedule (定时发送/清理)
```

运行时还包含 `internal/secure`（AES-GCM 加密盒）、`internal/auth`（密码与 TOTP）、`internal/config`（环境变量与版本）、`internal/textfmt`（验证码提取与文本排版）。

## 模块职责

| 模块 | 职责 |
| --- | --- |
| `main.go` | 加载配置、初始化加密盒 / 数据库 / 默认机器人 / 企业微信客户端 / Webhook 服务 / 媒体服务 / AI 客户端 / 流水线 / HTTP 服务，启动调度器；监听 SIGINT/SIGTERM 优雅退出 |
| `internal/config` | 读取环境变量、校验范围并给出默认值；`buildVersion` 为当前版本（3.8.0） |
| `internal/store` | SQLite 打开与迁移、所有表的 CRUD、关键词匹配 `match.go`、统计与清理 |
| `internal/httpapi` | 路由注册、认证/CSRF/角色/限流中间件、页面渲染、管理 API、推送与读取 API、诊断、导出导入、定时任务接口 |
| `internal/wecom` | 企业微信 API 客户端（获取 access_token、发消息、上传临时素材、下载媒体）、回调签名校验与 AES 解密、错误码转中文提示 |
| `internal/pipeline` | 入站消息队列与 worker：存档、媒体保存、关键词自动回复、AI 生成、Webhook 触发；出站自动回复队列与 worker |
| `internal/webhook` | 出站 Webhook 投递：签名、单次 5 秒超时、重试 1s/5s/25s（最多 4 次尝试）、并发上限 16、投递记录 |
| `internal/schedule` | 标准 5 段 Cron 解析、定时发送调度、`once` 错过判定、保留期每日清理 |
| `internal/media` | 媒体保存与去重、缩略图、格式校验、单文件大小与目录总容量限制、安全删除 |
| `internal/ai` | OpenAI 兼容 `/chat/completions` 客户端、Base URL 校验、并发信号量、每日限额、用量统计、结果缓存 |
| `internal/auth` | 密码哈希与校验、用户名/密码规则、TOTP 两步验证与恢复码 |
| `internal/secure` | 基于 `APP_SECRET_KEY` 的 AES-GCM 加解密，用于机器人 Secret、EncodingAESKey、Webhook 密钥、AI Key |
| `internal/textfmt` | 验证码提取与纯文本重排 |
| `web` | `go:embed` 嵌入模板与带内容哈希的静态资源；规范源在 `web/static` |
| `tools` | 前端构建、离线测试、匿名冒烟、备份脚本 |

## HTTP 入口与路由分层

| 层 | 路径 | 认证 | 说明 |
| --- | --- | --- | --- |
| 健康与公开资源 | `GET /healthz`、`/favicon.ico`、`/manifest.webmanifest`、`/sw.js`、`/assets/<name>` | 无 | 健康检查、PWA 资源 |
| 登录与初始化 | `GET/POST /setup`、`/signin`、`POST /login`、`POST /logout`、`GET /api/public/captcha-config`、`POST /api/public/login` | 无 | `/api/public/login` 仅在后台关闭人机验证时可用 |
| 管理页面 | `/`、`/setup-wizard`、`/send`、`/messages`、`/integrations`、`/users`、`/settings`、`/bots`、`/auto-reply`、`/schedules` | 会话 Cookie | 前端单页应用的不同入口 |
| 管理 API | `/api/admin/*` | 会话 Cookie + CSRF + 角色 | 机器人、规则、令牌、消息、Webhook、定时任务、配置、用户、审计、AI、诊断等 |
| 对外推送 | `GET/POST /{route}`、`POST /api/v1/send` | sendkey | 兼容 WeComchan 与 v1 JSON |
| 对外读取 | `GET /api/v1/messages`、`/api/v1/messages/{id}/media|thumb`、`/api/v1/media/{id}[/thumb]` | 只读 Token 或签名 | 拉取消息与媒体 |
| 企业微信回调 | `GET/POST /{route}/callback` | 企业微信签名 | URL 验证与消息入站 |
| 开发模拟 | `POST /api/dev/simulate-callback` | 管理员会话 + `DEV_MODE=1` | 仅本地开发 |

路由使用 Go 1.22 `net/http.ServeMux` 的方法 + 路径模式注册。

## 消息流转

### 1. 主动推送

```text
客户端 ──▶ GET/POST /{route} 或 POST /api/v1/send
  → 解析参数（query / JSON / form / multipart / 请求头）
  → 校验 sendkey（常量时间哈希比较，支持主 sendkey 与额外推送令牌）
  → 校验机器人存在且启用、参数与消息类型/长度
  → 推送限流（按 sendkey 哈希 + bot 与 IP，令牌桶）
  → 需要图片时解析 image_base64 / image_url（SSRF 校验、大小与格式校验、保存媒体）
  → 调用企业微信 API 发送（图片/文件先上传临时素材，48 小时缓存）
  → 消息落库（direction=out，记录来源 IP/UA/标签）
  → 返回 {errcode, errmsg, bot, message_id}
```

### 2. 回调入站

```text
企业微信 ──▶ GET /{route}/callback：验签、解密 echostr、校验 ReceiveID → 返回明文
企业微信 ──▶ POST /{route}/callback：验签解密、ReceiveID 校验、5 分钟防重放（timestamp|nonce）
  → 解析 XML 消息（文本/图片/语音/视频/文件/位置/链接/事件）
  → 入队 pipeline（容量 1000，8 worker；队列满返回 500 busy）
  → 存档消息（direction=in，附 extra 元数据）
  → 下载并保存媒体（图片/语音/视频/文件，视频缩略图），统一走 media/get，不落库临时 CDN 地址
  → 匹配自动回复规则（仅 text/image）
  → 触发 Webhook 转发（除非规则 forward_webhook=false）
  → 返回空 200 给企业微信
```

### 3. 自动回复与 AI

- 规则匹配：`internal/store/match.go`，按 `priority ASC, id ASC` 取第一条启用且可回复的规则；匹配前文本截断 4096 字节；RE2 正则。
- 机器人级限制：总开关、静默时段（支持跨午夜）、每发送者每小时上限；规则级冷却（内存记录）。
- 静态回复：模板变量渲染 → 长度与格式校验 → 验证码重排 → 写入占位出站消息并入队出站队列（容量 200，4 worker）→ 调用企业微信 API 发送并回写状态。
- AI 回复：创建 `generating` 占位消息 → AI 队列（容量 8，2 worker，并发信号量 2，单次超时 45 秒）→ 组装约 4000 字符上下文 → 调用 OpenAI 兼容接口 → 缓存、截断 2048 字节、验证码重排 → 回写并入队发送；失败按 `fallback_reply` → 静态回复 → `failed` 降级。

### 4. 出站 Webhook

- 每个机器人至多一个出站 Webhook（`outbound_webhooks`，bot_id 唯一）。
- 事件 `message.received` 与 `webhook.test`；请求体为 JSON，包含消息字段、`auto_reply` 结果、媒体信息与 `extra`。
- 签名：`X-Wecom-Notice-Signature: sha256=hex(HMAC-SHA256(secret, timestamp + '.' + body))`，时间戳为 Unix 秒；secret 为空不签名。
- 媒体链接由 `pipeline.signedMediaURL` 生成，使用 Webhook 签名密钥 HMAC，1 小时过期，需要配置 `PUBLIC_BASE_URL`。
- 投递记录写入 `webhook_deliveries`，支持手动重试。

### 5. 定时发送

`internal/schedule` 周期性扫描 `scheduled_messages` 中到期的任务，计算下次运行时间；支持 `once`、`daily`、`weekly`、`cron`；执行时按 payload 调用与主动推送相同的出站发送逻辑，结果写入 `schedule_runs` 并更新 `last_status` / `last_error`。

### 6. 读取 API

- 只读 Token（`wnr_` 前缀）以 SHA-256 哈希存储，支持绑定单个机器人与过期时间；明文仅创建时返回。
- `GET /api/v1/messages` 按 `after_id` 增量拉取，返回消息列表、媒体信息与 `next_after_id` / `has_more`。
- 媒体下载校验 Token 作用域，或使用带 `exp` / `sig` 的 1 小时签名链接。

## 数据模型

数据库文件默认位于 `DATA_DIR/wecom.db`，启动时自动执行幂等建表与增量迁移（当前结构版本 v10）。

| 表 | 用途 |
| --- | --- |
| `users` | 管理员/成员账号（`admin`、`member`）、密码哈希、禁用状态、最后登录时间 |
| `sessions` | 登录会话（Token 哈希主键、用户、过期时间、IP、User-Agent） |
| `audit_logs` | 审计日志（操作者、动作、详情、IP、时间） |
| `settings` | 键值设置（人机验证开关与配置、系统设置等） |
| `bots` | 机器人：名称、`route_suffix`、CorpID、加密的 Secret 与 EncodingAESKey、AgentId、回调 Token、ReceiveID、默认接收对象、sendkey 哈希与提示、启用状态 |
| `bot_send_keys` | 额外推送令牌（哈希、提示、标签） |
| `keyword_rules` | 自动回复规则（匹配条件、优先级、回复内容、冷却、是否转发 Webhook） |
| `bot_auto_reply_settings` | 机器人级自动回复设置（开关、静默时段、每发送者小时上限） |
| `ai_settings` | 全局 AI 设置（加密 API Key、Base URL、模型、超时、token 上限、每日限额、同意标记） |
| `ai_rule_configs` | 规则级 AI 配置（系统提示词、参考知识、上下文条数、备用回复） |
| `ai_usage` | 按自然日统计的 AI 调用次数、失败次数与 token 用量 |
| `messages` | 入站/出站消息：机器人、方向、类型、发送者、内容、媒体 ID、来源、状态、错误、回复关系、extra、来源标签/IP/UA、时间 |
| `message_media` | 媒体记录（类型、MIME、大小、相对路径、缩略图、过期标记） |
| `media_upload_cache` | 企业微信临时素材上传缓存（48 小时） |
| `outbound_webhooks` | 机器人出站 Webhook（URL、加密密钥、启用状态） |
| `webhook_deliveries` | Webhook 投递记录（状态、尝试次数、最后状态码与错误） |
| `api_tokens` | 只读 API Token（哈希、提示、类型、过期时间、最后使用时间） |
| `scheduled_messages` | 定时发送任务（类型、时间配置、payload、下次运行、最近状态） |
| `schedule_runs` | 定时任务执行记录 |
| `user_bot_access` | 成员可访问的机器人授权（无记录时兼容旧行为可访问全部） |
| `schema_migrations` | 已应用的数据库迁移版本 |

### 媒体文件

- 媒体保存在 `DATA_DIR/media/` 下，按内容去重，数据库记录相对路径与引用；
- 单张图片上限由 `MEDIA_MAX_IMAGE_BYTES` 控制，单个文件上限由 `MEDIA_MAX_FILE_BYTES` 控制，目录总量由 `MEDIA_STORAGE_MAX_MB` 控制；
- 清理时按引用计数回收物理文件；消息保留期清理会同时清理其关联媒体。

## 安全设计

### 凭据与加密

- `APP_SECRET_KEY` 作为根密钥（未设置时自动生成并保存到 `DATA_DIR/secret.key`，权限 0600）；
- 机器人 Secret、EncodingAESKey、Webhook 签名密钥、AI API Key 使用 AES-GCM 加密存储，接口不回显明文；
- 主 sendkey 明文只在生成时返回一次，数据库仅存哈希与提示；额外推送令牌、只读 Token 同样只存哈希；
- 配置导出使用用户提供的导出密码经 scrypt + AES-256-GCM 二次加密。

### 认证与会话

- 密码使用 argon2id 哈希（64MB 内存、3 次迭代、2 并行度）；支持 TOTP 两步验证与一次性恢复码；
- 会话 Cookie `wn_session`：HttpOnly、SameSite=Lax、HTTPS 下 Secure，有效期 12 小时；
- 登录限流：按 IP 与 IP+用户名，5 次 / 15 分钟窗口；
- 角色：`admin` 与 `member`；成员按 `user_bot_access` 授权机器人（管理员始终全部）；
- 修改密码踢出其他会话；管理员可踢出指定会话、重置用户 TOTP。

### 请求防护

- 管理写接口要求 `X-Requested-With` 非空且 `Origin`/`Referer` Host 同源（以 `PUBLIC_BASE_URL` 为基准）；
- 推送限流按 sendkey 哈希 + 机器人 与 IP 计数，超限返回 HTTP 429 `errcode=42901`；
- 出站 `image_url` 抓取限制为 http/https，拒绝内网/本机 IP、校验 DNS 解析与重定向目标，限制响应大小并校验图片格式；
- 回调 POST 使用 5 分钟重放缓存；`DEV_MODE` 在生产必须关闭；
- 响应头设置 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: strict-origin-when-cross-origin` 与 CSP（脚本/样式/验证码资源仅允许本站与阿里云 ESA 域名）；静态资源内容哈希、PWA Service Worker；前端 HTML 由 Go 模板渲染并自动转义。

### 隐私与日志

- 日志不记录 API Key、Token、sendkey 明文与消息正文；
- AI 功能需管理员明确知情同意后才会把消息内容与提示词发送给所选服务商；
- 支持配置消息、媒体与审计的保留天数，并可按引用安全清理。

## 并发与队列

| 队列 / 池 | 容量 / 并发 | 说明 |
| --- | --- | --- |
| 入站 pipeline | 队列 1000，8 worker | 满则回调返回 500 `busy` |
| 自动回复出站 | 队列 200，4 worker | 满则回复标记失败 |
| AI 生成 | 队列 8，2 worker；客户端并发信号量 2 | 单次调用超时 45 秒 |
| Webhook 投递 | 并发 16 | 单次超时 5 秒，重试 1s / 5s / 25s，最多 4 次尝试 |
| 保留期清理 | 调度器每 24 小时检查一次 | 仅配置保留天数时执行 |

HTTP 服务超时：`ReadHeaderTimeout 10s`、`ReadTimeout 30s`、`WriteTimeout 60s`、`IdleTimeout 90s`；退出时 10 秒优雅关闭窗口。

## 前端架构

- 原生 HTML / CSS / JS，无构建工具链与第三方运行时依赖；
- 规范源在 `web/static/`，由 `tools/ops/build_frontend.py` 合并/复制为带 10 位内容哈希的文件并更新 `web/templates/{app,signin,setup}.html` 引用；
- 合并样式：`app.css + integrations.css + design_system.css + 设计令牌`；合并脚本：`integrations.core.js → integrations.js → onboarding.core.js → auto_reply.js → app.js`；`theme.js`、`signin.js`、`setup.js` 独立输出；
- Go 通过 `go:embed` 嵌入 `web/static` 与 `web/templates`，静态资源注册到 `/assets/<name>`；
- PWA：`manifest.webmanifest` 与 `sw.js`（带哈希的 `/assets/sw.<hash>.js`），资源文件名带内容哈希以避免旧缓存；
- 页面通过同源 `fetch` 调用 `/api/admin/*`，自动附带 CSRF 所需请求头。

## 扩展性与已知限制

- 单实例 SQLite 架构，不支持多副本同时写入；水平扩展需改用外部数据库与共享存储；
- 冷却与 AI 回复缓存保存在进程内存中，重启后清空；
- 图片发送仅支持单张图片，`multipart` 上传的文件字段不用于图片（请用 `image_base64` 或 `image_url`）；
- AI 为文本模型对话，图片消息仅以 `[图片]` 占位参与；
- 兼容推送接口 `/{route}` 部分错误以 HTTP 200 + `errcode` 返回，调用方应检查响应体；
- 配置导出不包含用户账号、消息、媒体与 AI API Key。

## 相关文档

- [API 与接入](../guides/api.md)
- [自动回复与 AI](../guides/auto-reply.md)
- [配置说明](../guides/configuration.md)
- [运维指南](../guides/operations.md)
- [开发指南](../guides/development.md)
- [企业微信应用配置](../guides/wecom-setup.md)
