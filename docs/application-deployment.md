# 应用部署向导

入口：业务应用 → 新建应用。只有具备 `applications.create`、`jenkins.read`、`jenkins.trigger` 的账号可以使用；内置管理员默认拥有新功能，其他角色需要单独授权。业务和命名空间范围继续按交集校验。

## 操作流程

1. 选择业务、环境、命名空间，填写唯一应用名称和发布说明。
2. 选择 Deployment 或 StatefulSet；配置完整镜像版本、1–20 个副本、端口、CPU/内存申请及上限。
3. 添加普通环境变量，或引用同命名空间、已授权的 ConfigMap/Secret 键；私有镜像可引用已有 Docker registry Secret。服务账号令牌不能作为环境变量引用，Pod 默认不自动挂载服务账号令牌。
4. 可配置 HTTP 就绪检查。新 Deployment 明确使用 `maxUnavailable=0`、`maxSurge=1`，新实例连续就绪至少 30 秒后才替换旧实例。Java 21 默认探测业务端口 `/readyz`，项目须引入 Actuator 并允许访问该路径；缺失时保持未就绪，不退回仅探测端口。StatefulSet 可为每个副本创建独立 PVC，挂载至 `/data`；删除工作负载不会自动删除 PVC。
5. 服务器生成 Kubernetes YAML 和 Jenkinsfile，校验实际 Jenkins 语法，用户核对后选择“生成并部署”或“仅生成流水线”。修改配置会立即作废旧预览。
6. 在已有业务目录创建 `<命名空间大写>-<应用语义名>-BE/FE-K8S`，并加入目录内的环境视图。例如 `SHOPAPP/DEV-SHOP-APP-COURSE-API-BE-K8S`，视图为 `SHOPAPP/DEV`。登记业务台账，任务进度在“变更任务”中持续显示。

“仅生成流水线”保存 Jenkins 任务与台账，在应用目录显示为待首次部署。从应用详情或 Jenkins 链接可以执行首次构建。

## 部署与安全边界

新建不会覆盖同名 Deployment、StatefulSet、Service、台账或 Jenkins Job。生成的流水线固定命名空间的 kube-root-ca.crt 身份标识、工作负载名称和镜像仓库；运行时只接受关联仓库的镜像标签或摘要和副本数。所有 Groovy 中的配置内容都来自类型校验的配置对象；环境变量先序列化为 JSON，再以 base64 写入工作区，避免 shell/Groovy 字符串插值。敏感信息应使用 Secret 引用。

生成任务使用 sandbox，并在首次构建前设置全部参数定义，避免第一次 `buildWithParameters` 因无参数而失败。首次由平台发布使用 `CREATE_ONLY=true`；后续流水线更新只接受带本应用托管标记的资源。执行顺序为目标核对、服务端 dry-run、部署、rollout 验证；Jenkins 成功后平台还会独立核对镜像、目标副本、更新代数和就绪数量。

平台任务持久化请求编号和提交边界，重复请求复用任务。提交响应不确定时按 `RELEASE_ID` 查询队列和构建，不自动重复触发。已提交构建在平台重启后继续跟踪；重启前尚未完成的流水线创建步骤标为需核对，不自动重做外部写入。


`K3SOPS_APPDEPLOY_PROFILES` 按目标命名空间设置部署 kubeconfig，支持 Jenkins Secret file 凭据或 Agent 可读的绝对路径。没有配置的命名空间会在向导中禁用。配置方法见[组件接入说明](integrations.md#jenkins)。

应用部署支持已有镜像、Git 构建和可选的 NodePort 或 Ingress。为 StatefulSet 配置存储时，先核对 StorageClass 和副本。取消构建可使用对应 Jenkins 任务，平台会同步结果。

## 验证

单元测试涵盖生成资源、环境变量、凭据引用、同名保护、范围权限、预览失效、幂等提交与发布跟踪。实际接入后可用仅生成流水线和 `CHECK_ONLY=true` 验证自身的 Jenkins 语法和集群访问。


目录、环境视图、Maven 缓存及失败应用重试说明见 [Jenkins 应用目录](jenkins-application-layout.md)。
# 编辑已有应用的发布配置

在业务应用详情的“配置与 Nacos”中点击“编辑发布配置”；首次构建失败、尚无 Pod 的应用也在创建记录中提供同一入口。

- 支持调整 Git 仓库与分支、Dockerfile / Maven JDK 8 / 17 / 21、构建目录、Dockerfile 或 Jar 路径。
- 默认作业方式可选构建并发布、仅构建镜像、发布当前应用仓库中的已有镜像。Jenkins 参数定义与脚本默认值同时保存；每次发布仍可覆盖默认选项。
- 访问方式可改为集群内、NodePort、Ingress 或二者同时启用；保留当前容器端口、Pod、镜像、Nacos 与存储配置。已有工作负载同步其托管 Service / Ingress，未部署应用只保存供首次发布。
- 保存前展示变更、验证流水线并核对资源版本；保存不触发 Jenkins 构建。原流水线备份位于服务端数据目录的 `gateway-route-backups/`，仅服务账号可读。
- 使用 `applications.configure`、Jenkins 查看和发布权限，继续按业务与命名空间授权。手工流水线或复杂自定义入口会说明维护入口，避免覆盖自定义规则。
- 创建失败后的“使用当前配置重试”读取已保存的新分支、默认作业方式和访问配置；历史失败记录保持原结果。
