# Ops MCP 接入

Ops MCP 提供本机 stdio 客户端。集群凭据和 Jenkins Token 由平台保管，后端根据开发人员的账号、角色及业务和命名空间范围处理请求。个人 Token 支持分别创建和撤销，操作会记录到平台审计。

## 管理员设置

- `K3SOPS_MCP_PUBLIC_URL` 填开发人员可访问的平台根地址，例如 `https://ops.example.com`。平台可从应用顶栏或 `/mcp` 进入接入页。
- 正常共享部署使用 HTTPS。自签或私有 CA 使用客户端 `--ca-file` 指定公共 CA。仅受控内网使用 HTTP 时，显式设置 `K3SOPS_MCP_ALLOW_HTTP=true`。HTTP 模式仍校验来源地址。反向代理终止 TLS 时，`-mcp-trust-loopback-proxy` 只接受来自 loopback 代理的 HTTPS 头。
- 账号角色限制可见环境、应用和可执行动作。发布先生成计划并校验目标，提交后读取任务状态。环境变量编辑也使用计划和提交两步。
- 客户端可以用 `go build -o ops-mcp ./cmd/ops-mcp` 在 `backend/` 目录构建。要生成安装包，在仓库根目录运行下例并设置平台的 `K3SOPS_MCP_DIST_DIR` 指向服务可读的安装包目录。

```bash
python3 scripts/build-ops-mcp.py --out /srv/k3s-ops/mcp-dist --server https://ops.example.com
```

## 开发人员设置

1. 登录平台，在 MCP 页创建个人 Token，选取任务需要的权限。
2. 下载本机对应的客户端，解压到固定目录，与可选的公共 CA 放在受控目录。
3. 执行以下命令。登录时按提示粘贴本人 Token，客户端使用本机个人配置目录保存凭据。

```bash
ops-mcp login --server https://ops.example.com
ops-mcp doctor
ops-mcp config
```

将 `config` 输出添加到 AI 客户端的 MCP 配置。使用私有 CA 时，可在登录时附加 `--ca-file /path/to/ca.pem`。希望客户端从应用仓库读取 Git 分支和提交时，可附加 `--project-dir /path/to/source`。本机客户端可通过 `ops-mcp logout` 撤销当前 Token 并清除凭据。平台管理员也可在账号管理页撤销。

## 使用范围

- 使用 `release_options` 查看应用支持的发布方式。确认分支和提交，或镜像摘要后，生成发布计划并执行。通过 `task_get` 跟踪构建与集群状态。
- 使用 `logs_search` 或 `logs_diagnose` 查询日志并联合状态进行排查。
- 使用 `environment_get` 查看应用变量。修改使用 `environment_plan` 和 `environment_apply`，生效时追踪滚动更新。
- 使用 `ops_page_actions` 查询当前角色允许的页面操作，使用 `ops_page_call` 按对应流程执行。

发布或变更受平台和集群权限约束。已有外部流水线需先关联，声明可用的动作和运行验证方式。
