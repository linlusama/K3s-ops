# 部署指南

## Docker Compose

从仓库根目录执行。Docker 可以构建 Linux AMD64 或 ARM64 镜像。使用本机 Docker 时，默认生成对应架构的镜像。

```bash
install -m 600 .env.example .env
docker compose build
docker compose run --rm ops init --username admin
kubectl --context YOUR_CONTEXT config view --raw --minify --flatten |
  docker compose run --rm -T ops import-kubeconfig
docker compose up -d
docker compose ps
curl -fsS http://localhost:8080/healthz
```

使用新建管理员登录。导入命令通过标准输入写入 `/config/kubeconfig`。导入前确认该 context 对应的平台身份、服务端地址和证书。若 kubeconfig 中的 API Server 填写了 `127.0.0.1`，请使用容器可访问且符合证书的地址。依赖外部 `exec` 认证插件的连接可以通过原生二进制运行，或给容器补装所需的认证程序与配置。

| 设置 | 用途 |
| --- | --- |
| `K3SOPS_BIND_ADDRESS`、`K3SOPS_PORT` | Compose 主机侧监听地址和端口，预设为 `127.0.0.1:8080` |
| `K3SOPS_CLUSTER_ID`、`K3SOPS_CLUSTER_NAME` | 平台使用的集群标识与显示名 |
| `K3SOPS_KUBE_CONTEXT` | 覆盖 kubeconfig 的 `current-context` |
| `K3SOPS_CONFIG_DIR`、`K3SOPS_DATA_DIR` | 配置与数据目录，容器中分别为 `/config`、`/data` |
| `K3SOPS_DISABLE_SECRET_METADATA` | 容器默认跳过集群级 Secret 列表缓存。需要该列表时设为 `false` 并授权 |
| `ops-config`、`ops-data` | 分别保存账号、kubeconfig、环境映射、应用台账，以及任务、审计、会话和指标数据 |

平台初始化 `default`、`system` 两个环境映射。在平台的环境管理页添加实际命名空间，或用自己的 `environments.seed.yaml` 配置。配置文件里的 `clusterId` 应与平台的集群标识一致。配置与数据目录均需要平台进程有读写权限。

远程共享可在主机端口前配置 HTTPS 反向代理。代理应保留原业务路径，对于日志流和事件流关闭缓冲并设置足够的读超时。平台是单进程部署，任务、账号及审计使用本地文件，同一组数据卷按单副本运行。

## Linux 二进制

```bash
make build-linux GOARCH=amd64
make init-config
```

将 `backend/bin/linux-amd64/` 和初始化后的环境种子、台账复制到部署主机，ARM64 主机对应选择 `GOARCH=arm64`。以下假设部署目录为 `/srv/k3s-ops`，`config` 内已放好环境种子和台账。以具有该目录读写权限的服务用户运行。

```bash
cd /srv/k3s-ops
./k3s-ops-passwd -out ./config/accounts.yaml
K3SOPS_CONFIG_DIR=/srv/k3s-ops/config \
K3SOPS_DATA_DIR=/srv/k3s-ops/data \
K3SOPS_KUBECONFIG=/srv/k3s-ops/config/kubeconfig \
K3SOPS_DISABLE_SECRET_METADATA=true \
./k3s-ops-server -addr 127.0.0.1:8080
```

kubeconfig 解析支持显式 `-kubeconfig` 或 `K3SOPS_KUBECONFIG`、标准 `KUBECONFIG`、用户默认配置和集群内 ServiceAccount。可用 `-kube-context` 或相应环境变量选取 context。运行 `k3s-ops-server -help` 查看完整参数。

## 在 Kubernetes 中运行

1. 将构建好的平台镜像推送到集群可拉取的仓库。
2. 应用[只读 ServiceAccount 示例](../config/rbac/cluster-observer.yaml)，在目标 Deployment 中指定 `serviceAccountName: k3s-ops-observer`，并使用与账号相同的命名空间。保留该 Pod 的 ServiceAccount token 挂载，省略 kubeconfig。客户端使用集群提供的 API 地址、CA 和凭据。
3. 为 `/config` 和 `/data` 挂载持久卷，确保 UID `10001` 能写入。在可信环境生成 `accounts.yaml`，将其作为 Kubernetes Secret 注入初始化容器。把该文件以及环境种子、台账复制到可写配置卷。
4. 运行一个副本，容器端口 `8080`。为 `/healthz` 设置 HTTP 探针，首次加载 informer 的时间最多 60 秒。通过 Service 和既有 Ingress 发布，需要时再加镜像拉取 Secret。

## 验证与更新

`/healthz` 可达后，登录验证节点列表、目标环境和 Pod 日志。指标空白时核对 metrics-server 及其权限。集成连接需要按[组件接入说明](integrations.md)逐项核对。

升级前保存现有镜像版本及两个卷的备份。Compose 部署可保留旧镜像标签，重新构建后以同一项目名启动，再做健康检查和登录验证。回退时启动上一个已验证镜像。只有确认兼容性和数据需求后才恢复卷备份。账号哈希、kubeconfig 和审计数据的备份与源卷使用相同的访问限制。

开发时可运行 `make passwd`、`make dev-backend`，在另一个终端 `cd frontend && npm ci && npm run dev`。默认 Vite 监听 `5173`，通过 `K3SOPS_API_PROXY` 可指定后端。
