# K3s Ops

K3s Ops 是面向 Kubernetes 和 K3s 的自托管运维平台。一个平台实例连接一个集群，按命名空间管理多个环境。开发人员可以查看日志、维护应用配置、跟踪发布。运维人员可以管理集群资源、集成和操作权限。

## 快速开始

准备 Docker Engine 或 Docker Desktop、Compose v2，以及一份从容器网络可达的 kubeconfig。首次接入可使用[只读 RBAC 示例](config/rbac/cluster-observer.yaml)分配权限。

```bash
git clone https://github.com/linlusama/K3s-ops.git
cd K3s-ops
install -m 600 .env.example .env
docker compose build
docker compose run --rm ops init
kubectl config view --raw --minify --flatten | docker compose run --rm -T ops import-kubeconfig
docker compose up -d
curl -fsS http://localhost:8080/healthz
```

打开 [http://localhost:8080](http://localhost:8080)，用初始化时创建的账号登录。容器以非 root 用户运行，配置与数据保存在两个命名卷中。如需指定 Kubernetes context、从二进制运行或部署到集群内，参见[部署指南](docs/deployment.md)。

## 文档

- [功能说明](docs/features.md)涵盖集群、应用、发布、日志、权限与审计。
- [组件接入说明](docs/integrations.md)涵盖 Kubernetes、Jenkins、Harbor、Nacos、数据库、监控和 MCP。
- [部署指南](docs/deployment.md)涵盖 Docker Compose、Linux 二进制、集群内运行、备份与升级。
- [从 Git 创建应用](docs/application-source-build.md)说明 Node、Maven 与 Dockerfile 构建。
- [运维手册](docs/运维手册.md)说明日常运行与故障定位。

## 源码构建

需要 Go 1.27.1 或更新的兼容版本，以及 Node.js 22.22.2+（22.x）或 24.15.0+（24.x）。应用发布时选择的 Node.js 版本独立于平台构建版本。

```bash
make test
make build
make build-linux GOARCH=arm64
```

前端使用 Vue 和 TypeScript，后端使用 Go 和 client-go。平台可独立运行，Jenkins、Harbor、Nacos 和外部监控可以按需开启。

## 许可证

[Apache License 2.0](LICENSE)
