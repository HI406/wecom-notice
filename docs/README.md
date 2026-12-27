# 项目文档目录

本目录保存可公开到仓库的文档。文档按用途拆分，便于按需阅读和增量维护；包含真实生产环境、域名、服务器地址、账号、密钥或内部验收记录的文档不会进入 Git，仅保留在本地 `docs/private/`（已被 `.gitignore` 排除）。

## 阅读路线

- **第一次部署**：[部署指南](guides/deployment.md) → [企业微信应用配置](guides/wecom-setup.md) → [配置说明](guides/configuration.md)
- **对接推送或拉取消息**：[API 与接入](guides/api.md) → [自动回复与 AI](guides/auto-reply.md)
- **日常运维**：[运维指南](guides/operations.md) → [故障排查](guides/troubleshooting.md)
- **参与开发**：[开发指南](guides/development.md) → [架构设计](design/architecture.md) → [CONTRIBUTING.md](../CONTRIBUTING.md)

## 文档清单

| 文档 | 内容 |
| --- | --- |
| [部署指南](guides/deployment.md) | Docker Compose 部署、反向代理与 HTTPS、升级、备份恢复、健康检查 |
| [配置说明](guides/configuration.md) | 环境变量全表、系统设置、验证码、媒体限制与数据保留期 |
| [企业微信应用配置](guides/wecom-setup.md) | 创建自建应用、获取凭据、可信 IP、接收消息回调与测试 |
| [API 与接入](guides/api.md) | 主动推送（兼容 WeComchan 与 v1 JSON）、读取 API、媒体下载、出站 Webhook 事件格式与签名 |
| [自动回复与 AI](guides/auto-reply.md) | 匹配规则、模板变量、静默时段、限流冷却、AI 回复与降级策略、AI 摘要 |
| [运维指南](guides/operations.md) | 备份恢复、加密配置导出导入、诊断、会话、审计、清理、升级 |
| [开发指南](guides/development.md) | 本地运行、前端资源构建、测试与冒烟检查、目录结构 |
| [故障排查](guides/troubleshooting.md) | 常见问题与排查思路 |
| [架构设计](design/architecture.md) | 模块划分、消息流转、数据模型、安全设计与限制 |
| [工具说明](../tools/README.md) | 前端构建、测试、冒烟、备份等工具脚手架 |
| [变更记录](../CHANGELOG.md) | 版本历史与升级说明 |

根目录的 [README.md](../README.md) 提供项目简介、功能特性、截图与快速开始。

## 维护约定

1. 新增公开文档前先检查并脱敏：不得包含真实域名、公网 IP、服务器路径、账号密码、绑定人员姓名、ESA 身份标/场景 ID、企业微信 CorpID/AgentId/Secret、API Key、Token、sendkey、备份包哈希等生产信息。
2. 生产专用文档、部署交接与上线验收记录放在 `docs/private/`，禁止执行 `git add -f docs/private/`。
3. 公开示例统一使用占位符：域名 `wecom.example.com`、ESA 身份标 `esa-xxxxxxxx`、场景 ID `xxxxxxxx`、客户端 IP 使用 RFC 5737 文档地址（`203.0.113.0/24`、`198.51.100.0/24`、`192.0.2.0/24`）。
4. 文档按主题拆分，单一文档聚焦一个主题；行为变更时同步更新对应指南与 [CHANGELOG.md](../CHANGELOG.md)。
5. 截图统一放在 `docs/images/`，必须使用脱敏演示数据生成，不得出现真实账号、消息内容、域名或密钥。
