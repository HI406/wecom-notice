# 企业微信应用配置

wecom-notice 通过企业微信**自建应用**发送和接收消息。本文说明如何创建应用、获取凭据，并在 wecom-notice 后台完成配置与验证。

> 下文中的 `wecom.example.com` 为示例域名，请替换为你的 `PUBLIC_BASE_URL` 域名；`notify` 为默认机器人的推送路径后缀。

## 1. 创建企业微信自建应用

1. 管理员登录[企业微信管理后台](https://work.weixin.qq.com/)，进入「我的企业 → 企业信息」，记录**企业 ID（CorpID）**；
2. 进入「应用管理 → 自建 → 创建应用」，上传图标、填写应用名称并选择可见范围；
3. 创建完成后进入应用详情页，记录 **AgentId** 与 **Secret**。Secret 可能需要在企业微信客户端中查看或发送到企业微信。

## 2. 配置企业可信 IP

企业微信要求调用接口的服务器 IP 在应用的可信 IP 列表中：

1. 在 wecom-notice 后台「系统设置」中点击自动探测，或手动填写服务器的公网出口 IP；
2. 进入企业微信应用详情页 →「企业可信 IP」→ 配置，填入该公网 IP 并保存；
3. 若服务器经过 NAT 或代理出网，请填写实际访问 `qyapi.weixin.qq.com` 时使用的出口 IP。

未配置可信 IP 时，发送测试消息会失败，常见提示为“企业可信 IP 未配置”，详见 [故障排查](troubleshooting.md)。

## 3. 在 wecom-notice 中填写应用凭据

使用管理员登录 wecom-notice，打开「接入向导」（`/integrations`）或「机器人」页面：

1. 选择默认机器人或新建机器人，填写名称、推送路径后缀（`route_suffix`）；
2. 填写企业 ID（CorpID）、AgentId、Secret；
3. 按需填写默认接收对象：`touser`（成员账号，多个用 `|` 分隔）、`toparty`（部门 ID）、`totag`（标签 ID）。三者都留空时默认发送给 `@all`；
4. 保存后可点击「验证凭据」与「测试发送」，在企业微信中确认收到测试消息。

推送路径后缀规则：长度 1–32，只能包含小写字母、数字、短横线和下划线，且不能使用系统保留字（如 `api`、`assets`、`messages`、`settings`、`users`、`send`、`bots`、`setup`、`signin`、`login`、`logout`、`healthz`、`integrations`、`schedules`、`auto-reply`、`keywords`、`webhook`、`tokens`、`deliveries`、`dashboard`、`audit`、`dev`、`public`、`setup-wizard`、`favicon.ico`）。默认机器人的路径后缀为 `notify`。

## 4. 配置接收消息回调

如需接收成员发给应用的回复，需要在企业微信中开启「接收消息」API 回调。

### 4.1 在 wecom-notice 中生成回调凭据

在机器人配置或接收回复向导中点击「生成回调配置」，系统会生成并保存：

- **回调 URL**：`https://wecom.example.com/{route}/callback`，例如 `https://wecom.example.com/notify/callback`；
- **Token**：随机 32 位字母数字字符串；
- **EncodingAESKey**：随机 43 位字符串。

Token 与 EncodingAESKey 会加密保存，明文仅在生成时显示一次；如果遗失可重新生成，但需要同步更新企业微信后台。

### 4.2 在企业微信后台填写

1. 打开应用详情页 →「接收消息」→「设置 API 接收」；
2. 填写回调 URL、Token、EncodingAESKey；
3. 在 wecom-notice 中点击「准备验证」，再在企业微信后台点击保存。企业微信会向回调 URL 发送 GET 验证请求，程序校验签名、解密 `echostr` 并核对 ReceiveID 后返回明文；
4. 验证通过后，后台会记录回调验证时间（`callback_verified_at`），可在向导中看到状态。

说明：

- 回调 URL 必须能被企业微信公网访问且使用 HTTPS；请确保 `PUBLIC_BASE_URL` 配置正确；
- ReceiveID 默认使用企业 ID（CorpID），如你的应用使用单独的 ReceiveID，可在机器人配置中填写 `receive_id`；
- 未生成回调 Token 与 EncodingAESKey 时，回调接口返回 `callback not configured`；签名错误返回 `invalid signature`；
- 入站回调会校验 5 分钟重放缓存（`timestamp|nonce`），防止重复处理。

### 4.3 验证接收

1. 在企业微信中给应用发送一条文本消息（例如“测试”）；
2. 在 wecom-notice「消息记录」中确认出现该条入站消息；
3. 如配置了出站 Webhook 或自动回复，确认转发与回复符合预期。

本地开发环境可设置 `DEV_MODE=1`，登录后调用 `POST /api/dev/simulate-callback` 模拟入站消息（需先在向导中完成回调凭据生成），生产环境务必保持 `DEV_MODE=0`。

## 5. 获取推送地址与 sendkey

在机器人页面或发送通知向导中：

- **推送地址**：`https://wecom.example.com/{route}`，例如 `https://wecom.example.com/notify`；
- **主 sendkey**：点击生成后显示一次，格式为 `sk_` 开头；
- **额外推送令牌**：可为不同业务方分别创建多个推送令牌，单独撤销，权限与主 sendkey 等价；
- **JSON 推送接口**：`POST https://wecom.example.com/api/v1/send`，使用 `Authorization: Bearer <sendkey>`。

具体参数与示例见 [API 与接入](api.md)。

## 6. 可选：创建只读 API Token

如需后端程序通过 `GET /api/v1/messages` 拉取消息，在「令牌」页面创建只读 Token（`wnr_` 开头）：

- 可绑定到单个机器人，也可不绑定（可读全部机器人）；
- 可设置有效期（1–3650 天）或指定过期时间，留空表示永不过期；
- 明文仅在创建时返回，服务端只保存 SHA-256 哈希与提示片段。

## 7. 多机器人

一个 wecom-notice 实例可以添加多个机器人，每个机器人对应一个企业微信自建应用（也可以对应不同企业的应用），各自拥有独立的：

- 应用凭据与默认接收对象；
- 推送路径后缀、主 sendkey 与额外推送令牌；
- 回调 Token / EncodingAESKey；
- 出站 Webhook、自动回复规则与 AI 规则配置；
- 成员访问权限（管理员可在用户管理中为成员分配可访问的机器人）。
