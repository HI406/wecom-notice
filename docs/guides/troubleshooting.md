# 故障排查

按现象查找常见原因与处理方式。排查前先执行 `docker compose logs --tail=200 wecom-notice` 查看服务日志，并访问 `/healthz` 确认进程存活。

## 部署与启动

### 容器反复重启或无法启动

- 查看日志中的 `level=ERROR` 记录；常见原因是 `DATA_DIR` 不可写或数据库损坏。
- 确认挂载的 `./data` 目录权限允许容器用户（UID 100 / GID 101）读写；Docker 部署时容器以 `app` 用户运行。
- 确认 `.env` 存在且 `docker-compose.yml` 中的 `env_file` 路径正确。
- 修改 `.env` 后需要 `docker compose up -d` 重建容器，单纯 `restart` 不会重新读取环境变量文件。

### 健康检查不通过

```bash
docker inspect --format '{{json .State.Health}}' wecom-notice
curl -v http://127.0.0.1:18080/healthz
```

若容器内正常而宿主机不通，检查端口映射 `127.0.0.1:18080:8080` 与反向代理 upstream 端口是否一致。

## 登录与初始化

### 登录页提示人机验证失败或验证码不显示

- 检查 `.env` 中 `ESA_CAPTCHA_PREFIX`、`ESA_CAPTCHA_SCENE_ID`、`ESA_CAPTCHA_REGION` 是否正确（`ESA_CAPTCHA_REGION` 为 `cn` 或 `sgp`）；
- 后台「系统设置」中的验证码配置（`captcha_prefix`、`captcha_scene_id`、`captcha_region`）会覆盖环境变量，检查是否被改错；
- 本地开发可设置 `DEV_MODE=1` 跳过验证码，或在后台「系统设置」临时关闭「ESA AI 人机验证」；**正式环境必须保持开启**；
- 诊断接口会在后台关闭验证码时给出 `warn`。

### `/setup` 提示交接码错误

- `SETUP_CODE` 只从进程环境变量读取，修改 `.env` 后需重建容器；
- 未设置 `SETUP_CODE` 时程序会随机生成并打印在启动日志中，执行 `docker compose logs wecom-notice | grep -i setup` 查找；
- 首个管理员创建成功后，`/setup` 不再可用，后续账号由管理员在「用户管理」中创建。

### 登录返回 429

登录接口有限流：同一 IP、以及同一 IP + 用户名在 15 分钟窗口内最多 5 次失败尝试，触发后返回 429 并需等待窗口重置。确认不是自己输错后，可等待或从其他可信 IP 登录；不要通过关闭限流绕过。

### 管理接口返回 403（CSRF）

管理写接口要求请求头 `X-Requested-With` 非空，且 `Origin` 或 `Referer` 的 Host 与站点同源（配置了 `PUBLIC_BASE_URL` 时以其 Host 为准）。请检查：

- 反向代理是否改写了 `Host` / `X-Forwarded-Host`；
- `PUBLIC_BASE_URL` 是否填写了正确的对外地址（如 `https://wecom.example.com`）；
- 浏览器是否从不同域名访问（例如同时用 IP 与域名登录）；
- 第三方脚本调用管理接口时是否带上 `X-Requested-With` 请求头。

### 浏览器仍加载旧页面资源

前端静态资源带内容哈希文件名，但登录页/HTML 可能被浏览器或代理缓存。强制刷新（Ctrl+F5）；如使用了 CDN，确认 HTML 不长期缓存；Service Worker 通常会自动更新，必要时在浏览器开发者工具中注销旧 Service Worker。部署后可用 `node tools/smoke/smoke.mjs` 核对线上资源与本地构建是否字节一致。

## 企业微信回调与接收

### 回调 GET 验证失败

| 返回 | 原因 | 处理 |
| --- | --- | --- |
| `400 callback not configured` | 机器人未保存回调 Token / EncodingAESKey | 在后台机器人回调配置中保存凭据 |
| `403 invalid signature` | 签名校验失败 | 核对企业微信后台的 Token 与后台保存的一致；确认 URL 指向正确的 `/{route}/callback` |
| `400 decrypt failed` | 解密失败 | 核对 EncodingAESKey 是否为 43 位且与企业微信后台一致 |
| `403 receive id mismatch` | ReceiveID 不匹配 | 企业微信后台的 ReceiveID 必须等于机器人配置的 ReceiveID 或 CorpID |
| `404 bot not found` | 路由不存在或机器人已禁用/删除 | 核对 `route_suffix` |

另外确认企业微信后台回调 URL 为 HTTPS 公网地址且可达（`https://wecom.example.com/{route}/callback`），可信 IP 已配置。可在 `DEV_MODE=1` 下用 `POST /api/dev/simulate-callback` 绕过企业微信验证本地流程。

### 回调已配置但收不到消息

- 检查企业微信应用是否已开启「接收消息」并设置了 API 接收；
- 检查可信 IP 与企业微信侧是否报错；
- 查看服务日志是否有入站处理记录；入站队列容量 1000，队列满时回调返回 500 `busy`，检查出站/媒体处理是否阻塞；
- 确认消息类型是否在支持范围（文本、图片、语音、视频、文件、位置、链接、事件）。

### 登录后收不到 Webhook 转发

- 机器人 Webhook 需同时满足：`enabled=true`、URL 以 `http://` 或 `https://` 开头、已设置签名密钥；
- 规则关闭了 `forward_webhook` 时，命中规则的消息不会转发；
- 在后台「投递记录」（`GET /api/admin/deliveries`）查看每次投递状态与失败原因，可对失败记录手动重试 `POST /api/admin/deliveries/{id}/retry`；
- 投递单次超时 5 秒，失败按 1s / 5s / 25s 重试，共最多 4 次尝试；确认接收端公网可达并正确响应 2xx；
- 校验签名时注意原文为 `timestamp + '.' + body`，请求头为 `X-Wecom-Notice-Timestamp` 与 `X-Wecom-Notice-Signature: sha256=...`，时间戳为 Unix 秒。

## 主动推送

### 推送返回错误码

| HTTP | errcode | 含义 | 排查 |
| --- | --- | --- | --- |
| 200 | `40001` | invalid sendkey | 核对 sendkey；主 sendkey 在机器人页面查看，额外推送令牌可单独创建 |
| 200 / 400 / 502 | `40002` | 参数或发送校验失败 | 查看 errmsg：消息为空、类型不支持、文本超过 2048 字节、Markdown 超过 4096 字节、文本卡片缺少标题/URL 或超长等 |
| 404 | `40003` | bot not found or disabled | 路由不存在、机器人被禁用，或调用 `/api/v1/send` 时指定的 `bot` 与 Token 不一致 |
| 429 | `42901` | rate limit exceeded | 触发推送限流（默认每分钟 120 次、突发 30，按 sendkey 与 IP），等待后重试或调大 `PUSH_RATE_LIMIT_PER_MIN` / `PUSH_RATE_BURST` |
| 200 / 502 | `50001` | 企业微信接口失败或机器人配置不完整 | 核对 CorpID、AgentId、Secret、可信 IP；查看 errmsg 中的企业微信错误说明与服务日志 |

> 兼容接口 `/{route}` 的参数错误、sendkey 错误与企业微信发送失败可能仍返回 HTTP 200，请以响应体中的 `errcode` 为准。

### 第三方平台（Rin / Discord / 旧脚本）显示"测试成功"但实际没收到

部分第三方 webhook 平台（如 Rin 的「测试」按钮）只看 HTTP 状态码是不是 2xx，**不解析响应体里的 `errcode`**。当 sendkey 对不上（`errcode=40001`）或路由不存在（`errcode=40003`）时，平台仍会显示"测试成功"，但 wecom-notice 实际并未发出消息。排查方法：

- 到 wecom-notice 后台「消息记录」筛选对应机器人，看有没有新增一条 `source_label` 含你的推送令牌名、`direction=out` 的记录；
- 若没有记录，多半是 **sendkey 复制时多了空格/字符不一致**（如字母 o 与数字 0 混淆），或 **route 路径写错**；
- 参数既可放 JSON 请求体也可放请求头 `X-Sendkey` / `X-Msg` / `X-Msg-Type`（键名不区分大小写），两者混用也行，详见 [API 文档](api.md#主动推送兼容-wecomchan-的路径接口)。

### 发送图片失败

- 图片大小不能超过 `MEDIA_MAX_IMAGE_BYTES`（默认 2MB，允许 64KB–10MB）；
- `image_url` 仅允许 http/https 公网地址，内网、回环地址与重定向到内网的地址会被拒绝（SSRF 防护），且需要服务能访问外网；
- `image_base64` 支持 `data:` 前缀，解码后需为有效图片格式（PNG/JPEG 等）；
- 企业微信临时素材接口要求图片符合其格式与大小限制；
- 媒体存储达到 `MEDIA_STORAGE_MAX_MB` 上限后不再保存新入站媒体，请清理或调大上限。

## 读取 API 与媒体

### `/api/v1/messages` 返回 401 或 403

- `401 invalid token`：未带 `Authorization: Bearer <token>`、Token 错误或已被删除；
- `401 token expired`：Token 已过期，请重新创建；
- `403 token scope denied`：Token 绑定了某个机器人，却查询了其他机器人或全部机器人；使用未绑定机器人的 Token 或对应机器人的 Token；
- 注意读取 API 使用只读 API Token（`wnr_` 前缀），与推送 sendkey 不同。

### 消息中的媒体无法下载

- 响应中 `media.available=false` 表示媒体已过期清理、未成功保存或超出容量限制；消息本身仍会保留；
- 检查 `MEDIA_RETENTION_DAYS` 与 `MEDIA_STORAGE_MAX_MB` 配置；
- 签名链接 `/api/v1/media/{id}?exp=...&sig=...` 有效期 1 小时，过期需重新获取；
- 下载接口需要与消息读取相同的 Token 作用域；
- 视频缩略图仅在存在缩略图时提供 `thumb_url`。

## 自动回复与 AI

### 自动回复没有触发

按顺序检查：

1. 入站消息是否来自已验证的回调（主动推送不触发自动回复）；
2. 消息类型是否为 `text` 或 `image`（其他类型不参与自动回复）；
3. 机器人「自动回复」总开关是否开启；
4. 是否处于静默时段，或该发送者已达到每小时上限；
5. 是否仍在规则冷却时间内（`cooldown_sec`，默认 3 秒，按机器人 + 发送者 + 规则）；
6. 规则是否启用、优先级更高的规则是否已先命中（只取第一条命中规则）；
7. 规则是否有可回复内容（文本/Markdown 需 `reply_content`，文本卡片需标题与 URL）；
8. 查看出站消息状态与失败原因：回复超长（文本 >2048 字节、Markdown >4096 字节）、URL 非法、队列满（出站队列容量 200）等都会失败。

### AI 不回复或总是走备用回复

- 确认全局 AI 已启用、已勾选知情同意、API Key 已保存、Base URL 与模型名非空；
- 点击「测试连接」验证连通性（`POST /api/admin/ai/test`），检查超时（默认 20 秒）与模型名；
- 查看 AI 用量（`GET /api/admin/ai/usage`）确认是否达到 `daily_limit`（默认 200 次/自然日，按 Asia/Shanghai）；
- 规则需启用 `ai.enabled`；`textcard` 规则不支持 AI；
- 降级消息的 `extra` 中 `ai_fallback=true` 与 `ai_error` 记录了失败原因，可在消息详情原始数据中查看；
- AI 调用超时 45 秒、并发上限 2，高峰期可能排队或失败。

## 定时发送

### 定时任务没有按时发送

- 检查 `schedule_type` 与字段：`once` 使用 `run_at`；`daily` / `weekly` 使用 `time_of_day`（HH:MM）与 `weekdays`（1=周一 … 7=周日）；`cron` 为标准 5 段（分 时 日 月 周）；
- 时区默认 `Asia/Shanghai`，检查 `run_at` 是否带时区或按东八区理解；
- 查看任务运行记录与 `last_status` / `last_error`；`once` 任务超过宽限时间未执行会被标记为失败/跳过；
- 可用 `POST /api/admin/schedules/preview` 预览触发时间，或用 `/{id}/run` 立即执行验证内容配置。

## 运维与备份

### 备份脚本失败

- 必须在 Linux 下以有 Docker 权限的账户运行，且项目根目录存在 `.env` 与 `data/`；
- 脚本只操作 Compose 服务 `wecom-notice`；如服务名不同请调整；
- 若脚本异常中断后容器未恢复，手动执行 `docker compose up -d`；
- 备份目录权限为 `700`、归档为 `600`，若用其他用户恢复注意 `data/` 属主应为 `100:101`；
- Windows 检出后请确认脚本为 LF 行尾并用 `bash tools/ops/backup.sh` 执行。

### 反向代理后 IP 识别不对或 HTTPS 判定异常

- 程序仅当直连对端为回环/内网/链路本地地址时，才信任单值合法的 `Ali-Real-Client-IP`（阿里云 ESA 回源）或 `X-Real-IP` 请求头；否则使用直连 IP；
- HTTPS 判定顺序：`PUBLIC_BASE_URL` 为 https → TLS 直连 → `X-Forwarded-Proto` 首值；
- 建议直接配置 `PUBLIC_BASE_URL`，并在 Nginx 中设置 `proxy_set_header X-Real-IP $remote_addr;`；
- 若代理会传递客户端自带的 `X-Real-IP`，请在上游代理层清空不可信请求头（参见 [部署指南](deployment.md) 的 Nginx 示例）。

### 配置导入失败

- 确认导出密码正确（至少 8 位）且文件未被修改；
- 当前版本支持导入 `v1`–`v4` 导出文件；
- 先调用 `import/preview` 查看条目，再执行导入；
- 导入不会包含 AI API Key，导入后需重新填写。

## 仍然无法解决

收集以下信息后，在 GitHub 提交 Issue（注意脱敏，不要粘贴真实凭据、Token、sendkey、消息内容或服务器地址）：

- 版本号（`/healthz` 返回的 `version`）与部署方式；
- 相关日志片段（去除敏感字段）；
- 诊断接口结果中异常项；
- 复现步骤与期望/实际行为。

 安全漏洞请不要公开提交 Issue，按 [SECURITY.md](../../SECURITY.md) 私密报告。
