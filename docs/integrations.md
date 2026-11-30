# 组件接入说明

首次接入从 Kubernetes 开始，再按需求启用发布、配置或观测组件。示例使用 `staging` 命名空间和 `common` 业务。请替换为自己的命名空间、地址及凭据引用。

## Kubernetes / K3s

1. 应用 [Kubernetes 只读权限示例](../config/rbac/cluster-observer.yaml)或将其规则绑定到你的平台身份。将该身份的 kubeconfig 导入 Compose，集群内部署也可直接使用 Pod 的 ServiceAccount。
2. 从平台所在网络验证 API Server 地址、CA 与 context。K3s 的本机 kubeconfig 常指向 `127.0.0.1:6443`，外部容器需要能访问证书覆盖的入口。
3. 登录后在环境页关联业务命名空间，在应用台账补充名称、业务、发布 Job 和副本限制。未归属资源会显示在待分配范围。
4. 按需添加命名空间级写角色。平台角色控制页面和业务范围，Kubernetes RBAC 控制底层权限。查看日志需要 `get pods/log`，CPU 和内存需要 metrics API。
5. 默认容器跳过集群级 Secret 列表。启用时将 `K3SOPS_DISABLE_SECRET_METADATA` 设为 `false`，向平台身份授予所需的 `list/watch secrets`。该 Kubernetes 权限适用于 Secret 对象本身，平台列表查询只取元数据。按名称检查引用的功能可单独授予 `get secrets`，并以 `resourceNames` 限定范围。

基础写权限按实际功能参考 [RBAC 示例目录](../config/rbac/)。在有权限的环境核对 `kubectl auth can-i <verb> <resource> -n <namespace>`，再开启对应操作。

## Jenkins

在平台环境设置三项值，容器部署可写入本地 `.env` 或通过部署层注入。

| 配置项 | 填写内容 |
| --- | --- |
| `K3SOPS_JENKINS_URL` | Jenkins 基础地址，含实际上下文路径，例如 `https://jenkins.example.com` |
| `K3SOPS_JENKINS_USER` | 专用 API 用户 |
| `K3SOPS_JENKINS_TOKEN` | 该用户的 Jenkins API Token |
| `K3SOPS_JENKINS_FOLDERS` | 可选，业务到 Jenkins 文件夹名称数组的 JSON。首项用于新建，其余可用于关联既有托管任务 |
| `K3SOPS_APPDEPLOY_PROFILES` | Kubernetes 命名空间到 Jenkins kubeconfig 路径或 Secret file 凭据 ID 的 JSON |

下面是托管发布需要的配置示例。`Applications` 文件夹和对应的 Jenkins Secret file 凭据由管理员提前创建。

```dotenv
K3SOPS_JENKINS_FOLDERS='{"common":["Applications"]}'
K3SOPS_APPDEPLOY_PROFILES='{"staging":"credential:kube-staging"}'
```

Jenkins 需要 Pipeline、Git、Credentials Binding、Folders 等插件。将 API 用户的读取、创建、保存、触发和视图配置权限限制在接入的文件夹。如果只关联已有发布任务，授权读取和触发实际需要的 Job。为每个环境准备独立 kubeconfig，Agent 需要 `kubectl`、`base64`、Shell 等工具以及到集群 API 的连通性。源代码构建 Agent 还需要 Git、Docker，Maven 和前端模板分别使用 `unzip` 和 Python 3 等构建工具。已有 Job 的运行方式由它的流水线定义决定。

先在平台关联一个现有 Job 查看构建详情。新建应用可先选择“仅生成流水线”。确保应用的工作负载、流水线目录、目标命名空间和发布凭据一致，再执行首次发布。构建到验证的流程见[应用部署](application-deployment.md)和[从 Git 创建应用](application-source-build.md)。

## Git、镜像仓库与 Harbor

使用已有镜像时，填写集群能拉取的完整镜像名，在目标命名空间配置镜像拉取 Secret。从 Git 构建时，平台需要知道允许访问的仓库前缀和目标镜像仓库。示例中的值都是 Jenkins 凭据 ID 或 Kubernetes 资源名。

```dotenv
K3SOPS_APPBUILD_PROFILES='{"common":{"gitCredential":"application-git","gitPrefixes":["https://git.example.com/apps/"],"registryPrefix":"registry.example.com/apps","registryCredential":"registry-push","namespaces":["staging"],"imagePullSecret":"registry-pull"}}'
```

- Git 凭据需要读取应用仓库，镜像推送凭据需要写目标项目。Pod 的 `imagePullSecrets` 使用单独的只读凭据。
- Maven 构建模板使用公共 Maven/Eclipse Temurin 基础镜像。若构建机只能访问自建仓库，通过 Jenkins Agent 的 `K3SOPS_MAVEN_BUILDER_IMAGE`、`K3SOPS_JAVA8_RUNTIME_IMAGE`、`K3SOPS_JAVA17_RUNTIME_IMAGE`、`K3SOPS_JAVA21_RUNTIME_IMAGE` 指定相同版本的镜像。同一版本的 Maven builder 可设置固定镜像，多版本项目可为不同构建执行环境配置相应镜像。
- 前端模板使用对应版本的 Node 镜像与 Nginx。可在 Agent 设置 `K3SOPS_NODE_BUILDER_IMAGE`、`K3SOPS_NGINX_RUNTIME_IMAGE`。发布选择 Node 版本时，应同时保证使用兼容的依赖锁文件和产物命令。
- 设置 `K3SOPS_HARBOR_URL`、`K3SOPS_HARBOR_USER`、`K3SOPS_HARBOR_PASS` 后，可以用平台浏览 Harbor 项目、镜像标签和摘要。Harbor API 账号只需要目标项目的读取权限。

## Nacos

控制台接入使用 `K3SOPS_NACOS1_URL/USER/PASS`、`K3SOPS_NACOS2_URL/USER/PASS` 或 `K3SOPS_NACOS_DEV_URL/USER/PASS`。`URL` 填到 Nacos 上下文路径，例如 `https://nacos.example.com/nacos`。内置连接 ID 为 `nacos1`、`nacos2`、`nacos-dev`，适配的版本分别为 1.4.1、2.5.3、2.5.3。

新建应用时的配置和注册接入通过 `K3SOPS_APPNACOS_PROFILES` 设置。`instance` 指向已配置的控制台连接，`serverAddr` 是 Pod 可达的 Nacos 服务地址。`tenant` 是 Nacos 命名空间 ID。使用新建应用接入时，按平台校验配置为与目标 Kubernetes 命名空间同名。

```dotenv
K3SOPS_APPNACOS_PROFILES='{"staging-common":{"business":"common","namespace":"staging","instance":"nacos2","serverAddr":"nacos.ops-system.svc.cluster.local:8848","tenant":"staging","group":"APP_GROUP","configGroups":["APP_GROUP"],"discoveryGroup":"DISCOVERY_GROUP","metadataType":"local","secret":"nacos-application","usernameKey":"username","passwordKey":"password"}}'
```

控制台凭据由平台服务使用，业务 Pod 使用其命名空间内的 Secret。配置权限、服务注册权限和 Dubbo 元数据按 group 授予。创建前核对 Data ID、group、应用 SDK 与连接地址，部署后核对注册的实例和就绪副本。[Nacos 绑定与验证](application-nacos.md)

## MySQL、Redis、Elasticsearch 与消息队列

这些组件可使用现有实例，平台为应用提供连接变量和引用。启用平台的中间件状态查询时使用以下配置。

| 组件 | 平台状态查询配置 | 应用接入 |
| --- | --- | --- |
| MySQL | `K3SOPS_MYSQL_ADDR` 填主机与端口，用于 TCP 连通性检查 | JDBC URL、用户名和密码。推荐把密码放入命名空间内的 Secret |
| Redis | `K3SOPS_REDIS_SENTINEL_ADDR` 与可选 `K3SOPS_REDIS_PASS` | 按客户端配置主名、Sentinel 节点、认证与逻辑 DB，或填写单节点地址 |
| Elasticsearch | `K3SOPS_ES_URL` 与可选 `K3SOPS_ES_USER`、`K3SOPS_ES_PASS` | 应用所用 HTTP 地址、索引和权限由实际服务配置决定 |
| MQ | 由应用配置及其集成插件决定 | 按环境设置接入点、Topic、Group 和 Secret 凭据。确认共享实例上的消费隔离策略 |

应用数据库自动填写读取 `K3SOPS_APPDEPLOY_ENV_DEFAULTS` 中的 `DB_HOST` 和 `DB_PORT`，以及 `K3SOPS_APPDEPLOY_DB_PRESETS` 中的账号和 Secret 键。平台按命名空间生成 MySQL JDBC 地址，用户在向导填数据库名。应用代码或 Nacos 配置仍需消费这些变量。

```dotenv
K3SOPS_APPDEPLOY_ENV_DEFAULTS='{"staging":[{"name":"DB_HOST","source":"value","value":"mysql.staging.svc.cluster.local"},{"name":"DB_PORT","source":"value","value":"3306"},{"name":"REDIS_HOST","source":"value","value":"redis.staging.svc.cluster.local"}]}'
K3SOPS_APPDEPLOY_DB_PRESETS='{"staging":{"username":"app_runtime","passwordSecret":"application-db","passwordKey":"password"}}'
```

Redis、MQ 等其他变量可按命名空间设置默认值。非公开连接信息可用同命名空间 ConfigMap 引用，认证值使用 Secret 引用。可以在应用详情核对生成的值与当前 Pod 模板。更多说明见[应用环境变量](application-environment.md)。

## Prometheus、metrics-server 与 SkyWalking

- Kubernetes 资源即时指标使用 metrics-server。平台会定期采样生成历史视图。节点磁盘可由 node-exporter 提供，端口可通过 `-node-exporter-port` 调整。
- Prometheus 的查询入口使用 `K3SOPS_PROMETHEUS_URL`。同一地址从平台网络可达后，在插件页核对连接状态。
- SkyWalking 填 `K3SOPS_SKYWALKING_URL` 为 OAP HTTP 地址，按 OAP 查询时区设置 `K3SOPS_SKYWALKING_TIMEZONE`。应用侧自行安装兼容 JDK 的 Agent，配置 OAP gRPC 地址和认证。可按[观测接入说明](skywalking-observability.md)为 Maven 发布模板开启注入。

## MCP

管理员设置访问地址并分配角色。开发人员登录平台，从 MCP 页生成个人 Token，在本机用 `ops-mcp login` 通过隐藏输入完成绑定。查看权限使用 `ops-mcp doctor`，用 `ops-mcp config` 生成 stdio 客户端配置。构建与部署参数见 [MCP 接入](ops-mcp.md)。

## 配置存放

镜像、Git 工作区与发布文档可以包含连接名和示例。真实 kubeconfig、账号文件、集成凭据、业务地址清单应保存在部署环境。Compose 可将本地 `.env` 权限设为 `0600`，集群内部署可通过 Kubernetes Secret 注入。把 Secret 名、键名和 Jenkins 凭据 ID用于模板，凭据值由目标组件在运行时获取。
