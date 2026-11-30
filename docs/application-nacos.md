# 发布时接入 Nacos

入口：业务应用 → 新建应用 → 容器与配置 → 配置中心与注册中心。后端 Spring Cloud Alibaba 服务可选择配置中心、注册中心或同时启用；前端静态应用可保持关闭。

平台根据业务与 Kubernetes 命名空间选择对应的 Nacos 连接。管理员可以定义实例、命名空间、配置分组与服务发现分组。设置入口见[组件接入说明](integrations.md#nacos)。

## 配置绑定

填写注册服务名，以及每项配置的 Data ID 和 Group。业务专属配置分组由服务器固定，公共配置只允许使用已授权的 COMMON_GROUP。配置必须已存在且应用账号可读取；新配置可由拥有 Nacos 发布权限的管理员在「Nacos 配置」页面创建。Data ID、Group 相同的配置无法通过“新建”覆盖。

接入方式需要匹配应用已有依赖：

- Spring Config Import：适用于支持 `spring.config.import` 的 Spring Boot 2.4+ / Spring Cloud Alibaba 项目。
- Spring Bootstrap：适用于已经引入并启用 bootstrap 的兼容项目，通过 extension-configs 加载指定配置。

应用必须自行包含匹配版本的 Nacos Config / Discovery 客户端；平台不修改业务代码的依赖。带 `.yaml`、`.yml`、`.properties` 后缀的 Data ID 按名称识别格式；没有后缀的 Data ID 使用表单选择的 YAML 或 Properties 格式。配置数组的后续项按客户端规则覆盖前面的同名属性。

部署配置会注入 Spring 的 Nacos 地址、配置命名空间、业务分组、服务名、配置导入与注册开关。注册 IP 使用当前 Pod IP，端口使用容器端口。`SPRING_APPLICATION_JSON`、`SPRING_CONFIG_IMPORT`、`SPRING_CLOUD_NACOS_*` 等保留字段不能同时作为手填环境变量覆盖。

应用账号密码只通过同命名空间的 Secret 引用注入，Jenkinsfile、预览、任务参数不包含账号密码或配置内容。每个业务、每个环境拥有独立 Nacos 用户与 Secret。本业务配置及已授权公共配置保持只读，服务发现和 RPC 技术数据使用环境内共享权限；普通应用账号没有业务配置发布权限。

## 配置分组与 RPC 互调

连接中的以下字段分别管理不同用途，不能把 Nacos Group 与 Dubbo 接口的 `group` / `version` 混为一谈：

| 字段 | 用途 | 当前新绑定策略 |
| --- | --- | --- |
| `group` / `configGroups` | 业务配置默认分组及允许导入的配置分组 | 保留业务专属 Group 和已授权的 COMMON_GROUP |
| `discoveryGroup` | Spring Nacos Discovery 与 Dubbo Registry | 可为同一 Nacos tenant 设置共享发现分组 |
| `metadataGroup` | Dubbo 接口定义等 RPC 技术元数据 | K3SOPS_RPC_COMMON |
| `metadataType` | Dubbo 应用级元数据获取方式 | local，通过提供者的元数据服务获取 |

共享服务发现与业务配置读取使用独立的权限。各 Nacos 命名空间的同名 Group 相互隔离。

接口到应用的映射位于独立 `mapping` 技术分组。新策略允许环境内托管提供者发布自己的新接口映射，消费者读取跨业务映射，因此这一技术组与共享服务注册、RPC 元数据一起属于同一信任域；这不是相互不可信团队之间的服务写入隔离或 RPC 鉴权。业务配置分组不接受这一共享写权限。

### 兼容历史分组及多注册中心

显式启用共享发现策略时，业务账号拥有主注册分组读写权限，并可在同一环境、Nacos 实例和 tenant 中读取已配置的注册组以及 COMMON_GROUP、DEFAULT_GROUP 的 `naming/*`。业务配置权限单独授予。

应用声明多个 Dubbo 注册中心时，可以按已配置的只读订阅权限访问其他发现分组。预检会核对这些分组的读取权限。

每个命名注册中心仍应使用业务凭据：`username: ${NACOS_USERNAME}`、`password: ${NACOS_PASSWORD}`。不能仅设置单数 `dubbo.registry` 的账号便假定所有 `dubbo.registries.<id>` 都会继承；也不应在配置中用管理员账号绕过权限。保留客户端引用使用的 registry ID、Group 和 namespace；账号授权不能弥补目标分组缺少实际 Dubbo 提供者的问题。

使用应用级 Dubbo 注册时，平台的隔离策略使用 local 应用元数据模式。Dubbo 3.3.5 的 remote 模式可能把应用元数据 revision 用作 Nacos Group。平台注入 `DUBBO_APPLICATION_METADATA_TYPE=local` 及对应 Spring JSON 属性，将配置权限限制在已声明的组。

旧流水线、旧 Deployment 绑定缺少上述可选字段时，继续按记录中的原 Group 和原元数据模式运行、核对。平台更新不会批量迁移或重启旧业务服务。要加入共享服务域，应在应用「配置与 Nacos」中重新核对连接并按原发布流程应用，逐个验证调用；仅点击普通旧流水线发布，可能仍沿用已保存的旧绑定。旧提供者仍留在 COMMON_GROUP 或 DEFAULT_GROUP 时，消费者单独改为共享 Group 并不会自动迁移这些提供者。

## 预检与运行验证

已创建应用可在「业务应用 → 查看详情 → 配置与 Nacos」查看流水线保存的关联及集群当前生效的关联；多个环境实例分别选择，业务和 Kubernetes 命名空间不能在此修改。拥有 `applications.configure` 权限的用户可以编辑连接、接入方式、服务名及 Data ID，核对后保存。该权限依赖 `jenkins.read` 和 `jenkins.trigger`，并继续受业务、命名空间授权限制；默认仅管理员拥有。

编辑只支持能确认归属的向导托管流水线。提交前检查流水线空闲、配置读取权限和预览指纹；私有备份保存在平台数据目录的 `application-config-backups`（目录 0700，文件 0600）。已有工作负载通过原流水线的 `DEPLOY_EXISTING_IMAGE` 应用，保留当前镜像、副本数及其他运行设置；尚未创建工作负载时只保存，首次发布后生效。流水线、运行配置或 Nacos 内容变化后必须重新核对。提交和队列状态不确定时按任务编号核对，不重复触发。

注入同时兼容 Spring 标准环境变量名称（如 `SPRING_CLOUD_NACOS_CONFIG_SERVERADDR`）和既有业务代码使用的 `NACOS_SERVER`、`NACOS_NAMESPACE`、`NACOS_CONFIG_IMPORT` 等别名。应用监听端口与声明的容器端口保持一致；编辑已有应用时保留既有就绪探针，缺少探针则补充端口就绪检查。注册健康验证不以 Jenkins 成功代替。

预览时检查连接归属、命名空间、应用凭据、配置读取权限和同名注册服务冲突。读取到的配置只保存 SHA-256 摘要参与预览指纹；预览后配置变化必须重新确认。Jenkins 执行工作负载和访问资源的服务端预检及部署。

运行验证先检查镜像、全部副本和 Service / Ingress，再核对 Nacos 配置仍可读取。如果启用注册中心，只有当前所有就绪 Pod 的 IP、端口均出现在所选 Nacos 命名空间与绑定记录的服务发现分组中，且健康、启用，才通过验证。旧 Pod、错误端口、禁用或不健康实例均不能代替当前实例。任务会持续展示未通过的具体原因，超过验证期限则标为运行验证失败。健康注册通过不能代替真实 Dubbo 接口调用验证。

经向导绑定的 Deployment 后续通过 Jenkins 发布时，平台同样读取工作负载记录的 Nacos 绑定并核对健康注册。

Nacos 配置写入与读取可能有短暂同步延迟，发布任务会显示“同步中”并在限定时间内重试读回，超过期限才报告未通过验证。

配置读取预检不代表应用已消费配置。配置仍由 Nacos 动态管理；应用镜像回滚不会回滚配置。Nacos 配置发布任务可单独回滚；撤销一次新建配置时删除该任务创建的 Data ID，已有配置发布则恢复旧内容。

## 服务器配置

在部署环境设置下列环境变量。凭据可由 systemd 环境文件或 Kubernetes Secret 注入。

- `K3SOPS_NACOS_DEV_URL/USER/PASS`：平台访问开发环境 Nacos 的连接，凭据不返回浏览器。
- `K3SOPS_APPNACOS_PROFILES`：以连接 ID 为键的 JSON，包含 business、namespace、instance、serverAddr、tenant、group、configGroups、secret、usernameKey、passwordKey，以及可选的 discoveryGroup、metadataGroup、metadataType。省略可选字段时按历史策略兼容；当前新策略配置 metadataType 为 local。连接配置只保存 Secret 名称与键名。

共享技术分组由服务器策略指定，客户端表单不能自行指定任意目标分组来扩权。配置及服务发现预检使用实际业务账号；启动时核对现有账号与 Secret 归属并增补技术权限，不创建或重置账号密码。原有业务分组权限保留以兼容旧服务。

发布账号仍使用各命名空间独立的 Jenkins Kubernetes 凭据。Nacos 接入不增加 Jenkins 的 Secret 读取权限。

参考：[Nacos 2.5 与 Spring Cloud 接入](https://nacos.io/docs/v2.5/ecology/use-nacos-with-spring-cloud/)、[Spring Cloud Alibaba 配置导入](https://github.com/alibaba/spring-cloud-alibaba/blob/2023.0.3.2/spring-cloud-alibaba-starters/spring-alibaba-nacos-config/src/main/java/com/alibaba/cloud/nacos/configdata/NacosConfigDataLocationResolver.java)。
