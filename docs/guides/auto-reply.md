# 自动回复与 AI

自动回复用于在企业微信应用收到用户消息时，按规则自动回复文本、Markdown 或文本卡片；需要时还可以把规则交给兼容 OpenAI 接口的大模型生成回复。

> 自动回复依赖「接收回复」已打通：需要先在 [企业微信应用配置](wecom-setup.md) 中完成回调配置与验证。主动推送（`/{route}` 与 `/api/v1/send`）不会触发自动回复。

## 处理流程

```text
企业微信回调 → 入队（容量 1000，8 个 worker）
  → 消息存档 → 下载并保存媒体
  → 匹配自动回复规则（仅 text / image 消息）
  → 命中规则：生成回复并入队出站（队列 200，4 个 worker）
  → 按规则决定是否转发到出站 Webhook
```

- 仅 `text` 与 `image` 消息参与自动回复；语音、视频、文件、位置、链接与事件消息只存档、转发，不会触发自动回复。
- 每条入站消息只取**第一条**命中的规则：按 `priority` 升序、`id` 升序排序，数字越小优先级越高。
- 事件消息（`type=event`）不触发自动回复，但仍按事件消息转发到出站 Webhook。
- 机器人级「自动回复」总开关关闭时，所有规则都不生效。

## 规则字段

在后台「自动回复」页面或 `/api/admin/bots/{id}/keywords` 接口管理规则。

| 字段 | 说明 |
| --- | --- |
| `name` | 规则名称 |
| `enabled` | 是否启用 |
| `priority` | 优先级，数字越小越先匹配（同值按创建顺序） |
| `trigger_type` | 触发消息类型：`text`（默认）、`image`、`any`（`text` 或 `image`） |
| `match_type` | 匹配方式：`exact`、`contains`（默认）、`prefix`、`regex`、`all` |
| `keywords` | 关键词列表；`all` 表示全部关键词都需命中；`regex` 使用 Go RE2 语法，多个正则任一命中即可 |
| `case_insensitive` | 匹配时忽略大小写 |
| `cooldown_sec` | 同一机器人 + 同一发送者 + 同一规则的冷却秒数，`0` 表示不限制（新建默认 `3`，允许 0–3600） |
| `forward_webhook` | 命中规则后是否仍转发到出站 Webhook；关闭后即使未回复、在冷却中或静默时段，也会抑制转发 |
| `reply_type` | `text`（默认）、`markdown`、`textcard` |
| `reply_content` | 文本 / Markdown 回复正文；文本卡片为描述正文 |
| `reply_title` | 文本卡片标题（必填） |
| `reply_description` | 文本卡片描述 |
| `reply_url` | 文本卡片跳转地址（必填，`http://` 或 `https://`） |
| `reply_btntxt` | 文本卡片按钮文字，默认「详情」，最长 4 个字符 |

### 匹配方式说明

| `match_type` | 行为 |
| --- | --- |
| `exact` | 消息文本（去首尾空白后）与关键词完全相等（忽略大小写时按折叠比较） |
| `contains` | 消息文本包含任一关键词 |
| `prefix` | 消息文本以任一关键词开头 |
| `regex` | 任一正则命中；支持捕获组 `1`–`9` 供模板使用 |
| `all` | 所有关键词都必须出现 |

- 图片消息文本为空，按 `[图片]` 参与匹配。
- 匹配前文本最多截取 4096 字节，超出部分不参与正则匹配。
- 正则使用 RE2 语法（不支持反向引用、环视等 PCRE 特性）；忽略大小写时自动以 `(?i:...)` 包装。
- 规则至少需要有一个可回复内容：`text` / `markdown` 需要非空 `reply_content`，`textcard` 需要 `reply_title` 与 `reply_url`。

## 回复模板变量

所有回复类型都支持在正文、标题、描述、按钮文字与 URL 中使用模板变量：

| 变量 | 含义 |
| --- | --- |
| `{{content}}` | 收到的消息文本（图片为 `[图片]`） |
| `{{sender}}` | 发送者（企业微信 UserID） |
| `{{bot}}` | 机器人名称 |
| `{{bot_route}}` | 机器人路由（route） |
| `{{rule}}` | 命中的规则名称 |
| `{{date}}` | 当前日期（Asia/Shanghai），格式 `YYYY-MM-DD` |
| `{{time}}` | 当前时间（Asia/Shanghai），格式 `HH:MM:SS` |
| `{{match0}}`–`{{match9}}` | 正则匹配结果；`match0` 为整段匹配，`match1`–`match9` 为捕获组 |

- 未识别的变量原样保留，不报错。
- 正则捕获组未参与匹配时渲染为空字符串。
- 示例：用户发送 `订单 A123 已发货`，规则 `regex: 订单 ([A-Z]\d+)`，回复 `您的订单 {{match1}} 已进入发货流程（{{date}} {{time}}）`。

## 回复长度与格式校验

渲染后的回复会在发送前校验，超出限制会记录失败原因，不会发送：

| 类型 | 限制 |
| --- | --- |
| 文本 `text` | 不超过 2048 字节（UTF-8） |
| Markdown `markdown` | 不超过 4096 字节（UTF-8） |
| 文本卡片 `textcard` | `title` 不超过 128 字符；`url` 为 http(s) 且不超过 2048 字节；`description` 不超过 512 字符 |

### 验证码纯文本重排

机器人开启「验证码提取」（`captcha_extract_enabled`）后，如果文本或 Markdown 回复中命中验证码，会自动改为纯文本 `text` 并重新排版，避免验证码在 Markdown 中被拆散或渲染异常。入站推送侧同样会对主动发送的文本做该处理，详见 [API 与接入](api.md)。

## 静默时段与每小时上限

机器人级自动回复设置（`GET/PUT /api/admin/bots/{id}/auto-reply-settings`）：

| 字段 | 说明 |
| --- | --- |
| `enabled` | 自动回复总开关 |
| `quiet_start` / `quiet_end` | 静默时段，`HH:MM`；支持跨午夜（如 `22:00`–`08:00`）；两者必须同时填写或同时留空；开始与结束相同视为不启用 |
| `max_replies_per_hour_per_sender` | 同一发送者每小时最多自动回复次数，`0` 表示不限制，允许 0–1000 |

判断顺序：总开关 → 静默时段 → 每发送者小时上限 → 规则冷却。任一条件阻止回复时，本次不自动回复，但仍会按规则设置决定是否转发 Webhook。

> 静默时段、小时上限与冷却只影响自动回复；主动推送（`/{route}`、`/api/v1/send`）不受影响。

## AI 自动回复

规则可以把回复内容交给大模型生成，适用于开放问答类场景。AI 为**可选功能**，默认关闭，启用前需要完成知情同意并填写 API Key。

### 全局 AI 设置

在后台「系统设置 → AI」或 `/api/admin/ai/settings` 配置：

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `enabled` | `false` | 全局 AI 开关 |
| `consent` | `false` | 知情同意：消息内容、提示词与参考知识会发送给所选 AI 服务商 |
| `base_url` | `https://api.deepseek.com/v1` | OpenAI 兼容接口地址，仅允许 http/https，不能包含用户名密码、查询参数或锚点；自动去掉末尾 `/` 与 `/chat/completions` |
| `model` | `deepseek-chat` | 模型名，非空、无空白、不超过 128 字符 |
| `api_key` | 空 | 加密保存；接口只返回 `api_key_configured`，不会回显明文 |
| `timeout_sec` | `20` | 单次请求超时，允许 1–120 秒 |
| `max_tokens` | `512` | 最大输出 token，允许 32–4096 |
| `daily_limit` | `200` | 每日调用上限（按 Asia/Shanghai 自然日），`0` 表示不限制，允许 0–100000 |

全局 AI 生效需要同时满足：`enabled=true`、`consent=true`、已保存 API Key、`base_url` 与 `model` 非空。

- 支持任意兼容 OpenAI `/chat/completions` 的服务（如 DeepSeek、自建网关等），使用非流式请求。
- `POST /api/admin/ai/test` 用于测试连接，返回模型名、截断后的回复、耗时与 token 用量；要求已保存知情同意与 API Key。
- `GET /api/admin/ai/usage?days=7` 返回今日与最近 N 天（1–30）的调用次数、失败次数与 token 用量。

### 规则级 AI 配置

在规则对象的 `ai` 字段中配置（创建/修改规则时一并提交，结构如下）：

```json
{
  "ai": {
    "enabled": true,
    "system_prompt": "你是一个简洁、友好的企业微信助理。",
    "knowledge_text": "可选：公司产品说明、常见问题等参考知识",
    "context_messages": 6,
    "fallback_reply": "当前咨询较多，请稍后再试。"
  }
}
```

| 字段 | 说明 |
| --- | --- |
| `ai.enabled` | 该规则是否启用 AI 生成；`textcard` 规则不支持启用 AI |
| `ai.system_prompt` | 系统提示词，不超过 4000 字；为空时使用默认提示词 |
| `ai.knowledge_text` | 参考知识，不超过 8000 字，会附加在系统提示词后供模型参考 |
| `ai.context_messages` | 携带的近期对话条数，允许 0–20，默认 6 |
| `ai.fallback_reply` | AI 失败时的备用回复，不超过 2048 字节，支持模板变量 |

默认系统提示词：

> 你是一个简洁、友好的企业微信助理。请用中文回答，回复尽量简短（建议不超过 500 字），不要编造不确定的信息。

### 生成过程与限制

- 命中启用了 AI 的规则后，先创建一条 `generating` 状态的占位出站消息，再异步调用模型；生成完成后回写内容并入队发送。
- AI 队列容量 8，并发上限 2；单次调用超时 45 秒。
- 结果按「规则 ID + 当前消息内容」缓存，命中缓存标记 `ai_cached`。
- 上下文预算约 4000 字符：当前消息最多 2000 字，历史单条最多 1000 字；历史按同一机器人、同一发送者取最近 N 条（入站为 `user`，出站为 `assistant`），按时间正序拼装。
- AI 回复会被截断到 2048 字节并转为纯文本发送；命中验证码时同样重排。
- 图片消息在当前消息为空时以 `[图片]` 参与生成；模型无法看到图片内容。
- 每日调用次数达到 `daily_limit` 后不再调用模型，按降级策略处理。

### 失败降级顺序

模型未启用、超时、报错、返回空内容、达到每日上限或回复整理后为空时，依次降级：

1. 使用规则的 `fallback_reply`（渲染模板后截断至 2048 字节）；
2. 使用规则的静态回复内容（`reply_type` / `reply_content` 等）；
3. 两者都不可用时，把占位消息标记为 `failed` 并记录失败原因。

降级消息的 `extra` 会记录 `ai=true`、`ai_fallback=true` 与 `ai_error`（失败原因，不会发送到微信）；正常 AI 回复记录 `ai=true` 与 `rule_id` / `rule_name`。

## AI 消息摘要

`POST /api/admin/ai/summary` 供管理员手动对近期消息生成摘要，需要全局 AI 已启用并同意：

请求体字段：

| 字段 | 说明 |
| --- | --- |
| `range` | 时间范围（Asia/Shanghai）：`today`（默认，今日 0 点至当前）、`yesterday`（昨日）、`7d`（近 7 天） |
| `bot_id` | 可选，只汇总指定机器人；`0` 或不传表示全部机器人 |

- 最多纳入 300 条消息、约 12000 字符，单条消息最多 300 字，超出会截断并在响应的 `truncated` 中标记。
- 响应包含 `text`（摘要正文）、`model`、`range`、`message_count`（实际纳入条数）、`scanned_count`（扫描条数）、`truncated` 与 `usage`。
- 摘要结果仅返回给管理员，不落库、不会自动发送到企业微信。

## 相关接口

| 用途 | 接口 |
| --- | --- |
| 规则列表 / 新建 | `GET/POST /api/admin/bots/{id}/keywords` |
| 规则修改 / 删除 | `PUT/DELETE /api/admin/keywords/{id}` |
| 复制规则 | `POST /api/admin/keywords/{id}/duplicate` |
| 规则测试 | `POST /api/admin/bots/{id}/keywords/test` |
| 自动回复设置 | `GET/PUT /api/admin/bots/{id}/auto-reply-settings` |
| 全局 AI 设置 | `GET/PUT /api/admin/ai/settings` |
| AI 测试连接 | `POST /api/admin/ai/test` |
| AI 用量 | `GET /api/admin/ai/usage` |
| AI 摘要 | `POST /api/admin/ai/summary` |

## 注意事项

- 自动回复只对已通过验签的回调入站消息生效；主动推送不会触发规则。
- 冷却记录保存在进程内存中，重启后清空；静默时段、每小时上限与规则冷却不会因重启丢失配置。
- 自动回复会产生真实的对外消息，请先用测试消息或 `DEV_MODE` 模拟器验证规则，再开启生产规则。
- 启用 AI 前请确认企业合规要求：消息内容会发送给所选模型服务商，请勿在知识库或对话中处理不允许外发的信息。
