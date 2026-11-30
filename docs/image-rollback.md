# 指定版本回滚

业务应用 → 发布 → 回滚版本。第一版为独立 Jenkins 任务关联的单容器 Deployment，且镜像必须来自已关联 Harbor。共享流水线、多容器、初始化容器和未登记应用保持不可用，并展示原因。首批登记 test-b 的 73 个应用。

## 版本与结果

- 默认列出服务端记录中通过镜像及副本验证的历史版本；推荐最近一个不同于当前镜像的可用版本。
- 旧镜像在「从镜像仓库选择」中标为未验证，必须确认环境和配置兼容性。不会把 Jenkins SUCCESS 或 Harbor 入库等同于成功发布。
- 目标按 digest 固定；提交和 Jenkins 执行都核对 UID、resourceVersion 与原镜像。仅 JSON Patch 单容器镜像，保留副本数和其余配置。
- 完成时核对 Deployment observedGeneration、updated/ready/available replicas、所属 Pod 的实际 imageID，以及目标 digest、原副本数和 Pod 模板配置摘要。
- 运行验证最长 15 分钟。失败会保留任务和诊断信息；不会循环自动重试发布，也不自动改回其他版本。
- Nacos、ConfigMap/Secret 内容、数据库和外部依赖不随镜像回滚。配置摘要仅检测 Pod 模板差异，不代表外部配置版本一致。运行就绪不等于业务验收。

## 持久化与重复提交

`<data-dir>/releases.json` 原子落盘，文件权限 0600。先落盘预留工作负载，再触发 Jenkins。相同请求 ID 与参数只提交一次；同一工作负载执行中阻止另一次平台发布。记录不保存 Jenkins 敏感参数，只存参数指纹、镜像、操作者和原因。

后台每 10 秒独立核对任务，浏览器退出不影响。队列过期通过 queueId 查构建；回滚提交响应丢失时，还可按 RELEASE_ID 在队列和最近 100 个构建中精确恢复。无法确认的操作不重新发送。普通旧流水线若 POST 响应丢失且没有队列地址，需管理员到 Jenkins 核对；平台不会猜测最近构建。直接在 Jenkins 或 kubectl 操作不受平台锁控制，因此回滚还使用工作负载版本条件防止覆盖过期状态。

历史从启用此功能后积累，旧浏览器会话记录仍可跟踪，但不会冒充已经验证过的历史发布。只构建镜像、无镜像变化、后续已有其他 Jenkins 构建或无法核对的工作负载，均不记为已验证发布版本。

## 配置

- `K3SOPS_ROLLBACK_JOB=K3SOPS-IMAGE-ROLLBACK`
- `K3SOPS_ROLLBACK_TARGETS=/opt/k3s-ops/rollback-targets.json`
- 登记文件键为 `namespace/deployment`，值含 `container` 与完整 `repository`。
- 用 `scripts/provision-image-rollback.py --targets <json> --output <dir>` 生成 Jenkinsfile 和 config.xml。
- 先调用 Jenkins declarative pipeline validator 校验，再安装 job。更新 XML 必须使用 `Content-Type: application/xml; charset=UTF-8`。
- Jenkins job 使用 Groovy sandbox；不需要额外安装 jq。`CHECK_ONLY=true` 只做预检，可用于部署后检查，跳过镜像替换和 rollout。
- 更新登记范围时，平台登记文件和 Jenkins 生成脚本必须一起更新。配置不一致会拒绝执行。

## 验证

Go 回归覆盖落盘重启、幂等并发、工作负载锁、缺失镜像、环境冻结、共享任务拒绝、过期 UID/RV、未验证镜像确认、Jenkins 失败/响应不确定、真实 Pod 摘要与副本校验。前端检查兼容内网 HTTP 的请求 ID、跨会话恢复和退出登录时迟到响应。浏览器测试使用本地写入隔离代理；不会触发业务集群回滚。
