# 参与贡献

感谢你愿意改进 wecom-notice！提交 Issue 或 Pull Request 前，请先阅读以下约定。

## 开始之前

- 提交 Bug 前请先搜索已有 Issue，并提供版本号、部署方式、复现步骤与脱敏后的日志；
- 较大的功能或行为变更建议先开 Issue 讨论方案，再动手实现；
- 安全问题请按 [SECURITY.md](SECURITY.md) 私下报告，不要公开提交 Issue。

## 开发环境

- Go 1.22+（`go.mod` 声明版本）；
- Node.js 18+（运行 `tools/` 下的前端与工具测试）；
- Python 3.10+（运行 `tools/ops/build_frontend.py` 生成带哈希的前端资源）；
- 可选：Docker 与 Docker Compose，用于验证镜像与 Compose 部署。

更多说明见 [开发指南](docs/guides/development.md)。

## 修改代码的流程

1. Fork 仓库并从 `main` 创建分支；
2. 修改代码并补充对应测试；
3. 若修改了 `web/static/` 下的前端源码，运行 `python tools/ops/build_frontend.py` 重新生成带哈希资源并同步模板引用；
4. 本地执行校验：

   ```bash
   go test ./...
   node tools/run_checks.mjs
   ```

5. 提交 Pull Request，说明变更目的、行为差异与验证方式。

## 提交信息

提交信息使用 Conventional Commits 风格（与仓库历史保持一致），例如：

- `feat(api): 新增消息导出筛选参数`
- `fix(webhook): 修正重试时的签名时间戳`
- `docs(guides): 补充反向代理配置示例`

## 文档与截图

- 公开文档不得包含真实域名、服务器地址、账号、密钥、Token、sendkey 或生产数据；示例统一使用 `wecom.example.com`、`esa-xxxxxxxx`、`203.0.113.x` 等占位符；
- 行为或配置变更时，同步更新 `docs/guides/` 下对应文档与 `CHANGELOG.md`；
- 新增截图必须使用脱敏演示数据，放入 `docs/images/`。

## 许可证

提交贡献即表示你同意以 [Apache License 2.0](LICENSE) 授权你的贡献。
