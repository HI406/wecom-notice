# API 与接入

wecom-notice 提供三类对外接口：**主动推送**（把消息发到企业微信）、**消息读取**（拉取入站消息与媒体）以及**出站 Webhook**（把入站消息转发到你的后端）。所有示例中的域名 `wecom.example.com` 与密钥均为占位符。

## 认证方式总览

| 用途 | 凭据 | 获取方式 | 传递方式 |
| --- | --- | --- | --- |
| 主动推送 | sendkey（主 sendkey 或额外推送令牌，`sk_` 开头） | 机器人页面生成 / 推送令牌 | 请求参数 `sendkey`、请求头 `X-Sendkey` 或 `Authorization: Bearer` |
| 读取消息与媒体 | 只读 API Token（`wnr_` 开头） | 「令牌」页面创建 | `Authorization: Bearer <token>` |
| 企业微信回调 | 回调 Token 与 EncodingAESKey | 后台生成后填入企业微信 | 企业微信请求参数与签名 |
| 出站 Webhook | Webhook 签名密钥 | 后台 Webhook 设置 | 请求头 `X-Wecom-Notice-Signature` |
| 媒体短时下载链接 | HMAC 签名（`exp` + `sig`） | 随 Webhook 事件下发 | 查询参数，有效期 1 小时 |

sendkey 与只读 Token 相互独立：sendkey 只能发消息，不能读取消息；只读 Token 只能读消息，不能发送。

## 主动推送：兼容 WeComchan 的路径接口

```
GET  https://wecom.example.com/{route}?sendkey=...&msg=...
POST https://wecom.example.com/{route}
```

`{route}` 为机器人的推送路径后缀，默认机器人为 `notify`。参数可来自 URL 查询参数、JSON 请求体（`Content-Type: application/json`，上限 1 MB）、表单（`application/x-www-form-urlencoded` 或 `multipart/form-data` 的文本字段），以及请求头 `X-Sendkey`、`X-Msg`、`X-Msg-Type`。键名不区分大小写。

**参数放哪都行，任意混搭**：同一个 `sendkey` / `msg` / `msg_type` 可以分别走不同渠道——例如 `sendkey` 放请求头 `X-Sendkey`、`msg` 放 JSON 请求体，wecom-notice 会把几处收集到的参数合并后统一处理（后收集的覆盖先收集的：URL query → 请求头 → 请求体）。这适合 Rin、Discord 这类"凭证只能塞请求头、业务字段只能填请求体"的平台。注意：若同一个字段既在请求头又在请求体里出现，**以请求体为准**。

### 参数

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `sendkey` | 是 | 推送口令；也可用请求头 `X-Sendkey` 传递 |
| `msg` | 文本/Markdown 必填 | 消息内容。`text` 最多 2048 字节，`markdown` 最多 4096 字节 |
| `msg_type` | 否 | `text`（默认）、`markdown`、`image`、`textcard` |
| `touser` / `toparty` / `totag` | 否 | 接收对象覆盖。三者任一非空时**只使用本次传入的值**；全空时使用机器人默认接收对象（默认 `@all`） |
| `image_base64` | `image` 时二选一 | 图片 Base64，支持带 `data:image/...;base64,` 前缀；大小受 `MEDIA_MAX_IMAGE_BYTES` 限制 |
| `image_url` | `image` 时二选一 | 公网可访问的图片地址（仅 `http/https`，禁止内网与本机地址） |
| `title` | `textcard` 必填 | 卡片标题，最多 128 字 |
| `description` | 否 | 卡片描述，最多 512 字 |
| `url` | `textcard` 必填 | 跳转链接，必须以 `http://` 或 `https://` 开头，最多 2048 字节 |
| `btntxt` | 否 | 卡片按钮文字，默认「详情」，最多 4 字（超出截断） |

### 示例

```bash
# GET 查询参数
curl 'https://wecom.example.com/notify?sendkey=sk_example-sendkey-not-real&msg=hello'

# POST JSON（Markdown）
curl -X POST 'https://wecom.example.com/notify' \
  -H 'Content-Type: application/json' \
  -d '{"sendkey":"sk_example-sendkey-not-real","msg_type":"markdown","msg":"### 告警\n> 磁盘使用率 91%"}'

# POST 表单 + 请求头传口令
curl -X POST 'https://wecom.example.com/notify' \
  -H 'X-Sendkey: sk_example-sendkey-not-real' \
  -d 'msg=服务器重启通知&touser=zhangsan|lisi'

# 混合：sendkey 放请求头，msg/msg_type 放 JSON 请求体（Rin 等平台推荐）
curl -X POST 'https://wecom.example.com/notify' \
  -H 'Content-Type: application/json' \
  -H 'X-Sendkey: sk_example-sendkey-not-real' \
  -d '{"msg":"Rin 发布了新文章","msg_type":"text"}'

# 链接卡片
curl -X POST 'https://wecom.example.com/notify' \
  -H 'Content-Type: application/json' \
  -d '{"sendkey":"sk_example-sendkey-not-real","msg_type":"textcard","title":"部署完成","description":"v3.8.0 已上线","url":"https://ci.example.com/builds/42"}'
```

### 响应

```json
{"errcode":0,"errmsg":"ok","bot":"notify","message_id":123}
```

| errcode | 含义 | HTTP 状态 |
| --- | --- | --- |
| `0` | 发送成功 | 200 |
| `40001` | sendkey 无效 | 200 |
| `40002` | 参数错误（内容为空、超长、类型不支持、图片不合法等） | 200 |
| `40003` | 机器人不存在或已禁用 | 404 |
| `42901` | 触发推送限流 | 429 |
| `50001` | 机器人配置不完整或企业微信接口返回错误 | 200 |

## 主动推送：JSON 接口

```
POST https://wecom.example.com/api/v1/send
Authorization: Bearer <sendkey>
Content-Type: application/json
```

请求体字段与上表一致：`msg`、`msg_type`、`touser`、`toparty`、`totag`、`bot`、`image_base64`、`image_url`、`title`、`description`、`url`、`btntxt`。请求体上限 8 MB。

- `bot` 可选，填写时必须与 sendkey 所属机器人的 `route_suffix` 一致，否则返回 403；
- 该接口的 HTTP 状态码：成功 200；参数错误 `40002` → 400；机器人未找到 `40003` → 404；企业微信失败 `50001` → 502；未认证或 token 无效 `40001` → 401；`bot` 不一致 `40001` → 403；限流 `42901` → 429。

```bash
curl -X POST 'https://wecom.example.com/api/v1/send' \
  -H 'Authorization: Bearer sk_example-sendkey-not-real' \
  -H 'Content-Type: application/json' \
  -d '{"msg_type":"text","msg":"构建 #1024 成功","touser":"zhangsan"}'
```

```json
{"errcode":0,"errmsg":"ok","bot":"notify","message_id":124}
```

## 消息类型与内容规则

- **text**：纯文本，最多 2048 字节；
- **markdown**：最多 4096 字节；企业微信客户端对 Markdown 支持有限；
- **image**：`image_base64` 或 `image_url` 二选一，程序校验图片格式后上传为企业微信临时素材并缓存复用（48 小时内相同图片不重复上传）；
- **textcard**：`title` 与 `url` 必填，`description` 最多 512 字，按钮文字最多 4 字；
- **验证码提取**：机器人开启「验证码提取」时，`text`/`markdown` 内容中识别到验证码会被重排为纯文本发送，避免在微信中难以阅读；消息 `extra` 会记录 `captcha_extracted: true`；
- 所有主动推送都会写入「消息记录」（方向为 `out`），并记录来源（API、测试、定时任务或自动回复）、来源 IP 与 User-Agent。

### 远程图片地址的安全限制

`image_url` 仅支持 `http://` 与 `https://`；解析域名后会拒绝解析到内网、回环、链路本地等非公网地址的目标，并校验重定向目标与响应内容，防止 SSRF；下载大小受 `MEDIA_MAX_IMAGE_BYTES` 限制，且必须是受支持的图片格式。

## 读取 API

### 创建只读 Token

管理员在「令牌」页面创建，或调用 `POST /api/admin/tokens`。Token 以 `wnr_` 开头，明文只在创建时显示一次。可选参数：

- `name`：名称，默认「读取 Token」；
- `bot_id`：绑定机器人 ID，`0` 表示全部机器人；
- `expires_in_days`（1–3650）或 `expires_at`（RFC3339）；两者都留空表示永不过期。

### 拉取消息

```
GET https://wecom.example.com/api/v1/messages?after_id=0&limit=50&direction=in&bot=notify
Authorization: Bearer wnr_example-read-token-not-real
```

| 参数 | 说明 |
| --- | --- |
| `after_id` | 游标，只返回 ID 大于该值的消息，默认 0 |
| `limit` | 每页数量，默认 50，最大 200；超出范围按默认值处理 |
| `direction` | 可选，`in` 或 `out` |
| `bot` | 可选，按机器人 `route_suffix` 过滤；Token 绑定了其他机器人时返回 403 `token scope denied`；机器人不存在返回 404 |

响应示例：

```json
{
  "messages": [
    {
      "id": 125,
      "bot_id": 1,
      "bot_route": "notify",
      "bot_name": "默认机器人",
      "direction": "in",
      "type": "text",
      "from": "zhangsan",
      "content": "你好",
      "media_id": "",
      "received_at": "2026-12-27T08:00:00Z",
      "extra": {}
    },
    {
      "id": 126,
      "bot_id": 1,
      "bot_route": "notify",
      "bot_name": "默认机器人",
      "direction": "in",
      "type": "image",
      "from": "zhangsan",
      "content": "[图片]",
      "media_id": "wecom-media-id",
      "received_at": "2026-12-27T08:01:00Z",
      "media": {
        "available": true,
        "kind": "image",
        "mime": "image/png",
        "size": 20480,
        "media_id": "wecom-media-id",
        "file_name": "screenshot.png",
        "download_url": "https://wecom.example.com/api/v1/messages/126/media"
      }
    }
  ],
  "next_after_id": 126,
  "has_more": false
}
```

说明：

- `next_after_id` 为本页最大消息 ID，下一页把它作为 `after_id`；`has_more` 为 `true` 时继续拉取；
- 媒体消息（`image`、`voice`、`video`/`shortvideo`、`file`）会带 `media` 字段；若媒体因保留期清理已过期或未下载成功，则 `available` 为 `false`；
- 视频若有缩略图，`media.thumb_available` 为 `true` 并提供 `thumb_url`（指向 `/api/v1/messages/{id}/thumb`）；
- 认证失败返回 401 `{"error":"invalid token"}` 或 `{"error":"token expired"}`。

### 下载媒体

使用同一个只读 Token 下载消息媒体或视频缩略图：

```bash
curl -H 'Authorization: Bearer wnr_example-read-token-not-real' \
  -o screenshot.png 'https://wecom.example.com/api/v1/messages/126/media'
```

接口为 `GET /api/v1/messages/{id}/media` 与 `GET /api/v1/messages/{id}/thumb`，会校验 Token 的机器人作用域，响应带 `Cache-Control: private, max-age=300`。

### 短时签名媒体链接

出站 Webhook 事件中的 `media.download_url` 与 `media.thumb_url` 为带签名的短时链接：

```
GET https://wecom.example.com/api/v1/media/{message_id}?exp=1798348800&sig=<hex>
GET https://wecom.example.com/api/v1/media/{message_id}/thumb?exp=1798348800&sig=<hex>
```

- 使用 Webhook 签名密钥对媒体作用域、消息 ID 与过期时间做 HMAC 签名；
- 有效期 1 小时，过期或签名错误返回 403；
- 需要配置 `PUBLIC_BASE_URL` 且机器人配置了 Webhook 签名密钥才会生成签名链接。

## 出站 Webhook

收到企业微信入站消息后，可将其转发到你自己的 HTTP 服务。每个机器人可配置一个出站 Webhook：

- **URL**：必须以 `http://` 或 `https://` 开头；
- **签名密钥**：可选但强烈建议设置；为空时请求不携带签名；
- **启用开关**：需同时启用并填写 URL 才会投递。

### 请求格式

- 方法：`POST`，`Content-Type: application/json`，`User-Agent: WecomNotice/1.0`；
- 请求头：

| 请求头 | 说明 |
| --- | --- |
| `X-Wecom-Event` | 事件类型：`message.received` 或测试事件 `webhook.test` |
| `X-Wecom-Notice-Timestamp` | 发送时的 Unix 时间戳（秒） |
| `X-Wecom-Notice-Signature` | `sha256=<hex>`，计算方式见下文；未设置密钥时不发送 |

事件体示例（`message.received`）：

```json
{
  "event": "message.received",
  "message_id": 126,
  "bot": "notify",
  "from": "zhangsan",
  "type": "image",
  "content": "[图片]",
  "media_id": "wecom-media-id",
  "received_at": "2026-12-27T08:01:00Z",
  "auto_reply": {
    "rule_id": 3,
    "rule_name": "图片回执",
    "message_id": 127,
    "ok": true
  },
  "media": {
    "available": true,
    "kind": "image",
    "mime": "image/png",
    "size": 20480,
    "media_id": "wecom-media-id",
    "file_name": "screenshot.png",
    "thumb_available": false,
    "download_url": "https://wecom.example.com/api/v1/media/126?exp=1798348800&sig=0123abcd...",
    "thumb_url": ""
  },
  "extra": {}
}
```

字段说明：

| 字段 | 说明 |
| --- | --- |
| `event` | `message.received` 或 `webhook.test` |
| `message_id` | 入站消息 ID |
| `bot` | 机器人 `route_suffix` |
| `from` | 发送成员的 UserID |
| `type` | `text`、`image`、`voice`、`video`、`file`、`location`、`link`、`event` 等 |
| `content` | 消息的文本化摘要（媒体消息为 `[图片]`、`[语音]` 等，位置为 `[位置]`，事件为 `事件：<Event>`） |
| `media_id` | 企业微信媒体 ID（如有） |
| `received_at` | 消息时间（RFC3339，UTC） |
| `auto_reply` | 触发自动回复时的规则与回复消息信息；未触发时为空 |
| `media` | 媒体信息；可用时 `download_url` 为 1 小时有效的签名链接，视频有缩略图时提供 `thumb_url` |
| `extra` | 类型相关的附加字段，见下表 |

`extra` 可能包含的字段：`format`、`file_name`、`file_size`、`latitude`、`longitude`、`scale`、`label`、`title`、`description`、`url`、`event`、`event_key`。

测试事件（`webhook.test`）的 `from` 为 `system`，`content` 为「这是一条来自消息中转站的测试事件，收到说明转发与签名配置正常。」，用于验证连通性与签名。

### 签名验证

签名算法：`sha256=hex(HMAC-SHA256(secret, timestamp + "." + body))`，其中 `body` 为**原始请求体字节**，`timestamp` 为请求头 `X-Wecom-Notice-Timestamp` 的值。验证时请使用常量时间比较，并建议校验时间戳在可接受窗口内（例如 5 分钟）以防重放。

Node.js 示例：

```js
const crypto = require('node:crypto');

function verifyWebhook(secret, timestamp, rawBody, signature) {
  const expected = 'sha256=' + crypto
    .createHmac('sha256', secret)
    .update(timestamp + '.' + rawBody)
    .digest('hex');
  const a = Buffer.from(expected);
  const b = Buffer.from(String(signature || ''));
  return a.length === b.length && crypto.timingSafeEqual(a, b);
}
```

### 重试与投递记录

- 单次请求超时 5 秒；失败后按 1 秒、5 秒、25 秒延迟重试，共最多 4 次尝试；
- 出站投递最大并发 16；
- 收到任意 2xx 视为成功，记录为 `success`；重试耗尽记录为 `failed`；
- 管理员可在「消息记录 / 转发记录」中查看每次投递状态与错误，并调用 `POST /api/admin/deliveries/{id}/retry` 手动重试；
- 若某条自动回复规则设置了「不转发 Webhook」，命中该规则的消息不会触发转发。

## 入站消息类型

企业微信回调 XML 会被验签解密后解析为入站消息：

| 企业微信 MsgType | 存档类型 | content 摘要 | 媒体/附加信息 |
| --- | --- | --- | --- |
| `text` | `text` | 原始文本 | — |
| `image` | `image` | `[图片]` | 下载保存图片；`extra.has_pic_url` 表示原始消息带 PicUrl |
| `voice` | `voice` | `[语音]` | 下载保存语音；`extra.format` |
| `video` / `shortvideo` | 原类型 | `[视频]` | 下载保存视频，有缩略图时一并保存；`extra.format` |
| `file` | `file` | 文件名或 `[文件]` | 下载保存文件；`extra.file_name`、`extra.file_size` |
| `location` | `location` | `[位置]` + 位置名称 | `extra.latitude`、`longitude`、`scale`、`label` |
| `link` | `link` | 标题 | `extra.title`、`description`、`url` |
| `event` | `event` | `事件：<Event>`（有 EventKey 时附带） | `extra.event`、`extra.event_key`；不触发自动回复但会转发 |

媒体统一通过企业微信 `media/get` 下载保存到本地，不依赖临时 CDN 地址。

## 管理 API 概览

管理接口位于 `/api/admin/*`，使用登录会话 Cookie 认证；除 `GET` 外的写请求必须携带非空的 `X-Requested-With` 请求头，且 `Origin` 或 `Referer` 与站点同源（配置了 `PUBLIC_BASE_URL` 时以其 Host 为准）。成员与管理员权限不同，管理员专属操作对成员返回 403。

| 分组 | 典型路径 |
| --- | --- |
| 会话与账号 | `/api/admin/session`、`change-password`、`totp/*`、`users/*` |
| 概览与向导 | `/api/admin/dashboard`、`guide/status` |
| 机器人 | `/api/admin/bots`、`bots/{id}/verify`、`test-send`、`generate-callback`、`regenerate-sendkey`、`webhook`、`keywords`、`auto-reply-settings`、`sendkeys` |
| 配置导出导入 | `/api/admin/config/export`、`config/import/preview`、`config/import` |
| 消息与媒体 | `/api/admin/messages`、`messages/export`、`messages/{id}`、`messages/{id}/media`、`messages/{id}/thumb` |
| 转发与投递 | `/api/admin/webhook`、`deliveries`、`deliveries/{id}/retry` |
| 令牌 | `/api/admin/tokens`、`tokens/{id}` |
| 定时发送 | `/api/admin/schedules`、`schedules/preview`、`schedules/{id}/run` |
| AI | `/api/admin/ai/settings`、`ai/test`、`ai/usage`、`ai/summary` |
| 系统与运维 | `/api/admin/settings`、`detect-public-ip`、`diagnostics`、`sessions`、`audit`、`audit/export`、`maintenance/cleanup`、`media/storage`、`media/cleanup` |
| 开发模拟器（仅 `DEV_MODE=1`） | `POST /api/dev/simulate-callback` |

## 错误处理建议

- 推送调用方应以响应体中的 `errcode` 判断是否成功（兼容路径除机器人不存在与限流外均返回 HTTP 200）；
- 遇到 `42901` 时按 `Retry-After` 语义退避，或检查 `PUSH_RATE_LIMIT_PER_MIN` / `PUSH_RATE_BURST` 配置；
- 遇到 `50001` 时查看「消息记录」中的失败原因，常见为企业微信错误码（如可信 IP、Secret 错误、可见范围不包含接收人）；
- 读取 API 拉取失败时按 401/403 区分 Token 失效与作用域问题。
