# tools — 测试与可复用脚手架

这里集中放 wecom-notice 的**公开、可复用**测试与工程辅助工具。它们不需要安装 npm 依赖，不读取生产账号、密钥、Cookie 或消息内容。

> 生产配置、私有交接文档、备份包，以及带本机路径或个人域名线索的诊断脚本留在被忽略的本地目录，**不进入 Git，也不发布**。见文末“公开与本地私有的边界”。

## 目录

| 路径 | 用途 | 运行环境 |
| --- | --- | --- |
| `run_checks.mjs` | 自动发现并运行 `tools/tests` 下所有 Node 测试 | Node.js 18+ |
| `tests/frontend/` | 通知接入核心、配置建档的纯函数与发布资产一致性回归 | Node.js 内置 `node:test` |
| `tests/tooling/` | 冒烟工具自身的夹具与负向测试（无需访问真实站点） | Node.js 内置 HTTP/测试 |
| `smoke/smoke.mjs` | 对已部署站点做**匿名只读**的健康、安全配置、资源一致性、PWA 冒烟 | Node.js 18+，内置 fetch |
| `ops/build_frontend.py` | 从 `web/static` 的规范源生成带内容哈希的前端资产并更新模板引用 | Python 3.10+ |
| `ops/backup.sh` | 停服冻结 SQLite 后备份本项目 `.env` 与 `data/`，退出时恢复服务 | Linux、Bash、Docker Compose、GNU tar/gzip |
| `private/` | **仅本地**私有工具目录，已在 `.gitignore` 中忽略；不要强制加入 Git | 视具体脚本而定 |

## 快速开始

以下命令均在仓库根目录执行。

### 1. 离线回归（不联网）

```bash
node tools/run_checks.mjs
```

运行器用当前 Node 可执行文件发现所有 `*.test.cjs`，不需要通配符展开，Linux、macOS、Windows 命令一致。测试仅使用本地规范源、构建产物、临时回环 HTTP 服务和假数据（`example.com`、假密钥、RFC 5737 文档地址）。

### 2. 规范前端构建

```bash
python tools/ops/build_frontend.py
node tools/run_checks.mjs
```

脚本从规范源生成内容哈希文件并同步三个 HTML 模板的引用，同时删除已不被引用的旧哈希副本：

- 合并样式：`app.css + integrations.css + design_system.css + 设计令牌` → `app.<sha256前10位>.css`
- 合并脚本：`integrations.core.js → integrations.js → onboarding.core.js → auto_reply.js → app.js` → `app.<sha256前10位>.js`
- 独立脚本：`theme.js`、`signin.js`、`setup.js` 各自生成内容哈希文件
- 更新 `web/templates/app.html`、`signin.html`、`setup.html` 的引用

构建是确定性的纯文本处理，不访问网络；会把规范文本规范为 LF。修改规范源后应重新运行并把生成结果一并提交。Go 服务通过 `go:embed` 打包这些实际文件，仓库根目录的 `.gitattributes` 也约束这些文本在跨平台检出时保持 LF，避免嵌入字节与内容哈希失配。

每个生成文件首行含一行来源说明注释（`Generated from canonical sources by tools/ops/build_frontend.py`），便于区分规范源与生成物；该注释计入内容哈希，因此改变生成方式或格式也会得到新的文件名，避免旧 CDN 缓存命中同名旧字节。发布后可用 `tools/smoke/smoke.mjs` 验证线上文件名、字节摘要与本地生成物一致。

### 3. 部署后匿名冒烟

```bash
# 推荐：不要把真实地址写成文档/代码常量，使用环境变量
WECOM_SMOKE_BASE_URL=https://wecom.example.com node tools/smoke/smoke.mjs

# 或显式传参；--json 便于接入 CI，退出码 0 通过 / 1 检查失败 / 2 参数错误
node tools/smoke/smoke.mjs --base https://wecom.example.com --json
```

PowerShell 示例：

```powershell
$env:WECOM_SMOKE_BASE_URL = 'https://wecom.example.com'
node tools/smoke/smoke.mjs
```

它在当前仓库的 `web/static` 与线上公开页面之间比对，因此请用与部署版本匹配的本地工作区执行。选项：`--local-root <dir>` 指定另一份构建所在仓库根目录，`--timeout-ms <1000..120000>` 调整单请求超时。`--help` 查看用法。

执行的全部是**匿名 GET**，不登录、不使用/打印令牌或 Cookie、不发消息、不调用管理接口：

| 检查 id | 验证内容 |
| --- | --- |
| `health` | `/healthz` 为 200 且 JSON `status=ok` |
| `captcha-policy` | 公开人机验证配置已配置、已开启且未绕过（正式环境安全基线） |
| `signin-page` | `/signin` 可访问，入口引用了带内容哈希的主题/app 样式/signin 脚本 |
| `asset-parity` | 登录页引用的本地静态资源存在；哈希文件名与内容摘要一致；线上每个资源与本地字节级一致，能发现旧缓存或部署漂移 |
| `pwa-manifest` | 登录页声明 Manifest；可安装字段、3 个图标可用且与本地字节一致（图标使用内容寻址文件名，避免边缘旧缓存） |
| `service-worker` | 从登录页主题脚本解析实际注册的 `/assets/sw.<hash>.js`，核对 JavaScript 类型、`Service-Worker-Allowed: /` 及公开内容摘要与本地一致 |

**边界**：它不是完整功能验收。匿名脚本无法证明登录后的页面、消息真实送达、自动回复、AI、凭据配置或备份正确；这些需要独立的测试账号/授权验收。若用于本地开发实例且验证码故意关闭，`captcha-policy` 会按设计失败，不应把该失败当作生产通过。

## 可复用运维脚本

### 备份 `tools/ops/backup.sh`

在项目根目录、具有 Docker 权限的 Linux 账户下运行（脚本自行以自身位置向上两级定位项目）：

```bash
bash tools/ops/backup.sh
# 可选环境变量
BACKUP_DIR=~/backups/wecom-notice KEEP_DAYS=14 bash tools/ops/backup.sh
```

- 只暂停/恢复 Compose 中的 `wecom-notice` 服务，不触碰同机其他服务。
- 通过只读容器快照读取受保护的 `data/`，保留容器数据属主 `100:101`，校验归档后才原子发布。
- 备份文件默认权限 `600`，默认存放在 `~/backups/wecom-notice`，`KEEP_DAYS=0` 禁用轮转。
- **备份含明文 `.env`、应用凭据、数据库和微信消息/媒体，属于敏感材料**；不要提交、粘贴到聊天或上传公开存储。脚本应保持 LF 行尾；仓库已记录可执行位，Windows 检出后必要时用 `bash` 调用并确认行尾。
- 该脚本面向本仓库的 Docker Compose 部署布局；其他部署方式请先审阅后调整，恢复演练前先确认备份内容与权限。

## 贡献测试或工具

1. 优先纯 Node 核心逻辑和离线夹具；真实站点访问仅放入明确标注的冒烟/验收脚手架，默认只读匿名。
2. 测试数据用 `example.com` / `*.example.test`、`192.0.2.0/24` 等保留文档地址、`sk_test_…` 等明显假密钥、合成名称；不要抄真实机器人配置、用户消息、应用 ID/Secret、AgentId、通知密钥、管理员账号、服务器 IP、个人域名、Cookie、截图或导出备份。
3. 需要现场凭据的调试脚本、读取本机浏览器状态的脚本、真实地址/日志、私有部署手册放 `tools/private/` 或 `docs/private/`，这些目录均被忽略。**不要在公开脚本里注释掉真实令牌或本地绝对路径**。
4. 发布前执行：

   ```bash
   python tools/ops/build_frontend.py
   node tools/run_checks.mjs
   git status --short
   git diff --cached
   ```

   人工确认暂存区只有预期公开文件；如曾强制添加私有文件，先 `git rm --cached` 并清理历史后再推送。

## 公开与本地私有的边界

- `.env*`、`data/`、备份/发布归档、`docs/private/`、`tools/private/` 等由 `.gitignore` 排除。
- 本地 `tools/private/` 里的浏览器/Cookie 诊断脚本只适合本机一次排查：它带着私有域名线索、浏览器数据库路径参数或本机取证假设，并非通用测试套件，**不公开、不分发、不再纳入版本控制**。
- 备份和部署归档只保存在本地或受保护的运维环境；公开仓库只放源码、规范静态资产、测试/工具、脱敏公开文档。已推送内容若曾含敏感值，仅删除当前文件不够，还应轮换相关密钥并清理 Git 历史。
