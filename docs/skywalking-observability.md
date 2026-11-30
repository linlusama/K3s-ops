# SkyWalking 与观测工作台

## 连接 OAP

部署 SkyWalking OAP 与兼容的存储，在平台设置 `K3SOPS_SKYWALKING_URL` 指向 OAP HTTP 查询入口。可设置 `K3SOPS_SKYWALKING_TIMEZONE` 与 OAP 查询时区一致。Java Agent 使用 OAP gRPC 地址，两种入口各自配置。

在观测工作台选择环境、服务、时间窗口和 trace ID。服务名称使用 `<namespace>-<application>` 时，平台可以关联对应环境。应用日志若包含 trace ID，日志页可通过该字段查询。

## Java Agent

对于在 Maven 模板构建的应用，可在平台服务上设 `K3SOPS_SKYWALKING_INJECT=true`。为 Jenkins Agent 配置兼容 JDK 的 `K3SOPS_JAVA8_RUNTIME_IMAGE`、`K3SOPS_JAVA17_RUNTIME_IMAGE` 或 `K3SOPS_JAVA21_RUNTIME_IMAGE`。这些镜像需要安装 SkyWalking Agent 并通过 JVM `-javaagent` 启动。

在目标命名空间准备 `skywalking-agent-config` ConfigMap，填入以下键。

| 键 | 用途 |
| --- | --- |
| `SW_AGENT_ENABLED` | 由 Agent 镜像启动方式读取的启用开关 |
| `SW_AGENT_COLLECTOR_BACKEND_SERVICES` | OAP 的 gRPC 地址 |
| `SW_LOGGING_OUTPUT`、`SW_LOGGING_LEVEL` | Agent 日志输出及级别 |
| `SW_AGENT_SAMPLE` | 按 Agent 配置的采样参数 |
| `SW_AGENT_INSTANCE_NAME_MAX_LENGTH` | 实例名称长度上限 |

另外创建 `skywalking-agent-auth` Secret，键为 `SW_AGENT_AUTHENTICATION`。名称和实例名由部署模板注入。请求参数采集依赖对应 Agent 的插件及可选 `skywalking-parameter-capture` ConfigMap。可以先验证只采集链路和耗时，再根据数据保护要求开启参数采集。

已有应用可自行在构建镜像或部署配置中加入 Agent。上线后先在 OAP 核对应用实例上报，再用请求的 trace ID 检查链路和日志关联。
