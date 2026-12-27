# 开发指南

本指南说明如何在本地运行、构建、测试和调试 wecom-notice。参与贡献前请同时阅读 [CONTRIBUTING.md](../../CONTRIBUTING.md)。

## 环境要求

| 工具 | 版本 | 用途 |
| --- | --- | --- |
| Go | 1.22.12（`go.mod` 指定） | 构建与测试后端 |
| Node.js | 18+ | 前端回归测试与冒烟工具（仅用内置模块，无需 `npm install`） |
| Python | 3.10+ | 前端规范源构建脚本 `tools/ops/build_frontend.py` |
| Git | 任意较新版本 | 版本管理 |
| Docker + Compose（可选） | 较新版本 | 容器构建与部署验证 |

## 获取代码与本地运行

```bash
git clone https://github.com/HI406/wecom-notice.git
cd wecom-notice

# 准备本地环境变量
cp .env.example .env
```

本地开发建议修改 `.env`：

```dotenv
SETUP_CODE=dev-setup-code
APP_SECRET_KEY=请替换为32位以上随机字符串
LISTEN_ADDR=127.0.0.1:8080
DATA_DIR=./data
DEV_MODE=1
PUBLIC_BASE_URL=http://127.0.0.1:8080
```

`DEV_MODE=1` 会跳过登录人机验证并开放回调模拟器 `POST /api/dev/simulate-callback`，**仅限本地开发**。

启动方式（任选其一）：

```bash
# 直接加载 .env 后运行
go run .

# 或先构建再运行
go build -o wecom-notice .
./wecom-notice
```

服务默认读取进程环境变量，不会自动加载 `.env` 文件（`.env` 由 Docker Compose 的 `env_file` 注入）。本地运行时请用 `set -a; source .env; set +a; go run .`（Linux/macOS）、PowerShell 逐项 `$env:KEY='VALUE'`，或直接设置环境变量。

启动后访问：

- `http://127.0.0.1:8080/healthz` 健康检查；
- `http://127.0.0.1:8080/setup` 使用 `SETUP_CODE` 初始化管理员；
- `http://127.0.0.1:8080/signin` 登录后台。

未设置 `SETUP_CODE` 时，程序会在启动日志中打印一个随机生成的 12 位交接码。

### 使用 Docker 本地构建

```bash
docker build -t wecom-notice:dev .
docker compose up -d --build
```

`Dockerfile` 为多阶段构建：`golang:1.22-alpine` 编译静态二进制，`alpine:3.20` 运行，非 root 用户 `app`，暴露 8080 端口，数据目录 `/app/data`，内置 `HEALTHCHECK /healthz`。构建参数 `BASE_REGISTRY`、`GOPROXY` 可覆盖镜像源（默认 `GOPROXY=https://goproxy.cn,direct`，CI 中改为 `https://proxy.golang.org,direct`）。

## 前端资源

前端为原生 HTML / CSS / JS，无打包器。规范源位于 `web/static/`，Go 服务通过 `web/embed.go` 的 `go:embed` 打包生成后的带哈希文件。

```text
web/static/                规范源（直接编辑）与生成后的带哈希文件（如 app.<hash>.js、signin.<hash>.js）
  app.js app.css
  integrations.js integrations.core.js integrations.css
  onboarding.core.js auto_reply.js
  design_system.css signin.js setup.js theme.js sw.js
  manifest.webmanifest、图标与 logo.svg
web/templates/             app.html / signin.html / setup.html（引用带哈希的资源）
```

修改规范源后必须重新构建：

```bash
python tools/ops/build_frontend.py
node tools/run_checks.mjs
```

构建脚本是确定性的纯文本处理，不访问网络：

- 合并样式：`app.css + integrations.css + design_system.css + 设计令牌` → `app.<sha256前10位>.css`；
- 合并脚本：`integrations.core.js → integrations.js → onboarding.core.js → auto_reply.js → app.js` → `app.<sha256前10位>.js`；
- 独立脚本：`theme.js`、`signin.js`、`setup.js` 各自生成内容哈希文件；
- 更新 `web/templates/{app,signin,setup}.html` 中的引用；
- 删除不再被引用的旧哈希副本。

生成文件首行带有 `Generated from canonical sources by tools/ops/build_frontend.py` 注释并计入哈希。**不要直接编辑带哈希的生成文件**，并记得把生成结果与规范源一并提交。仓库 `.gitattributes` 约束文本文件使用 LF，避免嵌入字节与内容哈希失配。

## 测试与检查

### Go 测试

```bash
go test ./...
go vet ./...
```

### 离线回归测试

```bash
node tools/run_checks.mjs
```

运行器自动发现 `tools/tests` 下的 `*.test.cjs`，使用 `node:test`，不依赖第三方包、不联网、不读取生产配置。覆盖：

- `tools/tests/frontend/`：通知接入核心、配置建档的纯函数与发布资产一致性；
- `tools/tests/tooling/`：冒烟工具自身的夹具与负向测试。

### 部署后匿名冒烟

```bash
WECOM_SMOKE_BASE_URL=https://wecom.example.com node tools/smoke/smoke.mjs
node tools/smoke/smoke.mjs --base https://wecom.example.com --json
```

检查 `/healthz`、人机验证策略、登录页资源、静态资源字节一致性、PWA Manifest 与 Service Worker，全部为匿名 GET，退出码 `0` 通过 / `1` 失败 / `2` 参数错误。本地实例若故意关闭验证码，`captcha-policy` 会按设计失败。详见 [tools/README.md](../../tools/README.md)。

### 提交前检查清单

```bash
python tools/ops/build_frontend.py
go test ./...
node tools/run_checks.mjs
git status --short
git diff --cached
```

确认暂存区只包含预期公开文件，不含 `.env`、`data/`、备份、截图中的真实信息或私有文档。

## 项目结构

```text
main.go                 入口：加载配置、初始化各组件、启动 HTTP 服务与调度器、优雅退出
internal/
  config/               环境变量解析、默认值、版本号
  store/                SQLite 存储、数据模型、迁移、关键词匹配
  httpapi/              HTTP 路由、认证/CSRF/限流中间件、管理 API、推送与读取 API
  wecom/                企业微信 API 客户端、回调验签与加解密、错误码转换
  pipeline/             入站处理流水线：存档、媒体、自动回复、AI、Webhook 转发
  webhook/              出站 Webhook 投递、HMAC 签名与重试
  schedule/             定时发送与 Cron 解析、保留期清理
  media/                媒体文件保存、去重、大小与容量限制
  ai/                   OpenAI 兼容客户端、配置校验、用量统计
  auth/                 密码哈希、用户名/密码规则、TOTP
  secure/               AES-GCM 加密盒（凭据与 API Key 加密保存）
  textfmt/              验证码提取与文本排版
web/                    go:embed 前端资源、模板与规范静态源
tools/                  前端构建、测试、冒烟、备份脚本
docs/                   公开文档
assets/                 仓库 Logo 等资源
```

更详细的模块职责、消息流转与数据模型见 [架构设计](../design/architecture.md)。

## 本地调试技巧

### 回调模拟器

`DEV_MODE=1` 且以管理员登录后，可调用 `POST /api/dev/simulate-callback` 模拟企业微信入站回调，验证自动回复、Webhook 转发、消息类型展示与向导流程。请求体字段：`route`、`from`、`content`、`msg_type`、`media_id`、`format`、`thumb_media_id`、`file_name`、`file_size`、`event`、`event_key`、`location_x`、`location_y`、`scale`、`label`、`title`、`description`、`url`。未指定 `route` 时使用默认机器人；机器人需已在配置向导第 5 步保存回调 Token 与 EncodingAESKey。

### 指向模拟企业微信服务

设置 `WECOM_API_BASE` 为本地模拟服务地址，可在不调用真实企业微信 API 的情况下测试发送与媒体上传流程。

### 日志

日志为 JSON 结构化输出到 stdout，按 `slog` 字段检索即可；开发时可直接观察入站入队、自动回复匹配、Webhook 重试与调度器日志。

## 常见开发问题

- **前端修改不生效**：忘记运行 `python tools/ops/build_frontend.py`，或直接改了带哈希的生成文件；
- **登录页要求验证码**：本地设置 `DEV_MODE=1`，或在后台「系统设置」关闭人机验证；
- **没有收到回调**：检查机器人回调配置与 `PUBLIC_BASE_URL`，本地可用模拟器验证；
- **更多问题**：见 [故障排查](troubleshooting.md)。
