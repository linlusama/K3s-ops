# 应用访问方式

业务应用 → 新建应用 → 容器与配置，选择访问方式：

| 方式 | 生成资源 | 地址 |
| --- | --- | --- |
| 仅集群内 | Service | `<应用>.<命名空间>.svc.cluster.local:<端口>` |
| NodePort | NodePort Service | 就绪节点 IP + API Server 自动分配端口 |
| Ingress | ClusterIP Service + Ingress | `http(s)://<域名>/<路径>` |
| Ingress + NodePort | NodePort Service + Ingress | 同时提供域名与节点端口 |

多个就绪 Pod 使用相同 selector，由同一 Service 分发流量。StatefulSet 始终保留同名无头 Service；选择外部访问时增加 `<应用>-access` Service。平台不直接暴露每个 Pod IP。

Ingress 默认域名为 `<应用>.<命名空间>.local`，路径默认为 `/`，显式选择集群已有的 IngressClass。仅适用于 HTTP/HTTPS；路径按 Prefix 匹配、原样转发，不自动重写。HTTPS 引用同命名空间已存在的 TLS Secret，服务端检查权限、类型、证书私钥匹配、有效期和域名。

域名生成与 DNS 配置是两步。平台创建 Ingress 规则，不修改 DNS 或 hosts。需将域名解析到控制器入口，页面与任务结果会显示这一要求。NodePort 也需要客户端网络能访问集群节点；平台不会自动开放路由器、防火墙或公网映射。

预览及提交均检查权限、同名资源、控制器和已有域名/路径冲突。NodePort 由 API Server 分配，不在前端预占，避免并发选择同一端口。Jenkins 对所有生成的 Service 与 Ingress 执行归属校验、服务端 dry-run 和创建，平台独立核对实际 Service、端口、Ingress 规则以及工作负载状态后，显示实际访问地址。

生成的地址可在创建任务窗口、变更任务详情和资源入口查看。资源入口的 Ingress 项仍遵守业务与命名空间授权范围。仅生成流水线时不创建集群资源，不展示尚未分配的真实 NodePort。

当前 test-b 使用 `k3s-ops-app-deployer` 独立部署凭据。除基础 [app-deployer-rbac.yaml](jenkins/app-deployer-rbac.yaml) 外，访问能力使用 [app-access-rbac.yaml](jenkins/app-access-rbac.yaml)：只为该命名空间增加 Ingress 创建/更新权限，为平台只增加 IngressClass 读取权限。没有扩大到其他命名空间，不授予删除或 Secret 读取权限。
