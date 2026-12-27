<p align="center">
  <img src="assets/wecom-app-logo.png" alt="wecom-notice Logo" width="96" />
</p>

# wecom-notice

一个面向**企业微信自建应用**的消息中转与通用收发服务：既能把外部系统的告警、通知主动推送到企业微信，也能接收成员回复的消息，存档、自动回复、转发到你自己的后端。

[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.22-00ADD8.svg)](go.mod)
[![Version](https://img.shields.io/badge/version-v3.8.0-1f6f5c.svg)](CHANGELOG.md)

> 当前版本：v3.8.0。完整变更记录见 [CHANGELOG.md](CHANGELOG.md)。

## 界面预览

| 登录页 | 工作台 |
| --- | --- |
| ![登录页](docs/images/signin.png) | ![工作台](docs/images/dashboard.png) |
| **发送消息** | **消息记录** |
| ![发送消息](docs/images/send.png) | ![消息记录](docs/images/messages.png) |
| **自动回复** | **接入向导** |
| ![自动回复](docs/images/auto-reply.png) | ![接入向导](docs/images/integrations.png) |

截图使用脱敏演示数据生成。

## 功能特性

- **多机器人管理**：一个实例可接入多个企业微信自建应用，各自拥有独立的发送路由、回调地址、密钥与配置。
- **主动推送**：兼容 WeComchan 风格的 `GET/POST /{route}` 推送，同时提供 `POST /api/v1/send` JSON 接口；支持文本、Markdown、图片、链接卡片（textcard）消息。
- **接收回复**：配置企业微信回调后，成员发送的文本、图片、语音、视频、文件、位置、链接与事件消息会被验签解密、存档，并按需下载媒体到本地。
- **转发与拉取**：入站消息可带 HMAC-SHA256 签名转发到自建 Webhook（失败自动重试，可在后台重试），也可通过只读 API Token 用 `GET /api/v1/messages` 拉取，并支持短时签名媒体链接。
- **关键词自动回复 2.0**：支持精确/包含/前缀/正则/任意消息匹配，支持文本、图片触发、模板变量、静默时段、单人限频、规则冷却、是否继续转发 Webhook。
- **AI 辅助**：兼容 OpenAI 接口的模型配置，可按规则生成自动回复（失败降级备用回复或静态回复），并支持消息记录 AI 摘要与用量统计。
- **定时发送**：支持单次、每天、每周与 5 段 Cron 表达式，按 `Asia/Shanghai` 时区执行，带运行记录与失败原因。
- **引导式接入向导**：发送通知与接收回复分别提供分步向导，可直接复制配置示例，并在真实微信中完成测试。
- **安全与运维**：会话管理、两步验证（TOTP）、成员-机器人访问权限、推送限流、操作审计、登录人机验证（阿里云 ESA AI 验证码）、加密的配置导出/导入、一键诊断、数据保留期清理。
- **现代 Web 界面**：原生 HTML/CSS/JS 内嵌打包，响应式布局、多套配色主题，支持 PWA 安装。

## 快速开始（Docker Compose）

准备一台安装了 Docker 与 Docker Compose 的 Linux 服务器，并已有一个企业微信自建应用（创建方法见 [企业微信应用配置](docs/guides/wecom-setup.md)）。

```bash
# 1. 获取代码
git clone https://github.com/HI406/wecom-notice.git
cd wecom-notice

# 2. 准备环境变量
cp .env.example .env
# 编辑 .env：至少修改 SETUP_CODE、APP_SECRET_KEY、PUBLIC_BASE_URL、ESA_CAPTCHA_*
# APP_SECRET_KEY 可用 openssl rand -hex 32 生成

# 3. 启动服务
docker compose up -d

# 4. 查看日志（若未设置 SETUP_CODE，日志中会打印一次性部署交接码）
docker compose logs -f wecom-notice
```

服务默认只监听宿主机回环地址 `127.0.0.1:18080`，由本机 Nginx/Caddy 等反向代理提供 HTTPS 访问；可直接访问 `http://127.0.0.1:18080/setup` 或你的对外域名完成管理员初始化：

1. 打开 `/setup`，输入 `SETUP_CODE`，创建首个管理员账号；
2. 登录后在「接入向导」中填写企业微信应用的 CorpID、AgentId、Secret，配置接收回调并完成测试；
3. 按页面生成的地址与密钥接入你的推送脚本或业务后端。

生产环境部署、HTTPS 反向代理、升级与备份恢复见 [部署指南](docs/guides/deployment.md)。

## 从源码构建

需要 Go 1.22+；前端资源已随仓库提交，无需额外构建步骤：

```bash
go build -o wecom-notice .
APP_SECRET_KEY=$(openssl rand -hex 32) SETUP_CODE=change-me ./wecom-notice
```

也可以自行构建镜像：

```bash
docker build -t wecom-notice:local .
```

本地开发、前端资源构建与测试方法见 [开发指南](docs/guides/development.md)。

## 文档导航

完整文档索引见 [docs/README.md](docs/README.md)，常用入口：

| 文档 | 内容 |
| --- | --- |
| [部署指南](docs/guides/deployment.md) | Docker Compose 部署、反向代理、HTTPS、升级、备份恢复 |
| [配置说明](docs/guides/configuration.md) | 环境变量、系统设置、验证码、媒体与保留期策略 |
| [企业微信应用配置](docs/guides/wecom-setup.md) | 创建自建应用、获取凭据、配置回调与可信 IP |
| [API 与接入](docs/guides/api.md) | 主动推送接口、读取 API、出站 Webhook 事件格式与签名验证 |
| [自动回复与 AI](docs/guides/auto-reply.md) | 规则匹配、模板变量、静默时段、限流与 AI 辅助回复 |
| [运维指南](docs/guides/operations.md) | 备份恢复、配置导出导入、诊断、审计、清理与升级 |
| [开发指南](docs/guides/development.md) | 本地运行、前端资源构建、测试与冒烟检查 |
| [故障排查](docs/guides/troubleshooting.md) | 常见问题与排查思路 |
| [架构设计](docs/design/architecture.md) | 模块划分、消息流转、数据模型与安全设计 |

## 安全提示

- 请勿将 `.env`、`data/`、备份归档、`docs/private/`、`tools/private/` 提交到 Git；仓库已通过 `.gitignore` 排除这些路径。
- 生产环境请务必设置强随机的 `SETUP_CODE` 与 `APP_SECRET_KEY`，并保持 `DEV_MODE=0`。
- `APP_SECRET_KEY` 用于加密保存企业微信 Secret、回调 EncodingAESKey 与转发密钥，部署后不要随意更换；更换后已保存的凭据需要重新填写。
- 如发现安全问题，请不要公开提交 Issue，按 [SECURITY.md](SECURITY.md) 中的方式反馈。

## 参与贡献

欢迎提交 Issue 与 Pull Request，提交前请阅读 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 许可证

本项目基于 [Apache License 2.0](LICENSE) 开源。
