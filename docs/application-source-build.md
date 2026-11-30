# 从 Git 创建应用

应用与发布 → 新建应用，先选“前端应用”或“后端服务”，再选择 Deployment / StatefulSet 和目标业务、环境、命名空间。应用类型决定构建流程，工作负载类型决定副本与存储方式，两者独立。进入容器与配置后默认使用“从 Git 构建”，无需预先创建镜像；已有版本可以选择“使用已有镜像”。

构建模板：

- 前端 Node 静态站点：配置 Node 版本、npm / pnpm / Yarn、自定义构建命令与产物目录。保留现有 `FRONTEND_BUILD_COMMAND` 参数名；可选 `FRONTEND_INSTALL_COMMAND` 自定义依赖安装，留空时按包管理器与锁文件安装。构建命令在所填构建目录内的 Node 容器执行，静态产物必须包含 `index.html`，支持 `dist`、`build`、`dist/build/h5` 等目录。只复制经过目录与链接边界检查的产物到 Nginx 镜像，默认支持 SPA 路由和静态资源 404；可选择仓库内的 Nginx server 配置来设置 API 代理。Nginx 监听配置的容器端口，前端默认 80 与 HTTP `/` 就绪检查。
- 仓库 Dockerfile：构建目录相对于仓库根目录，Dockerfile 路径相对于构建目录。支持 Node、Go、Python 及已有 Dockerfile 的 Java 等项目。
- Maven / JDK 8、17、21：使用 Maven 构建容器打包，并生成 Java 运行镜像。多模块项目可指定 `server/target/*.jar` 等产物路径；自动检测时只接受唯一可执行 Jar，避免误部署其他模块。此模板执行 `clean package -DskipTests`，需要自定义构建与测试步骤的项目应使用仓库 Dockerfile。

Nuxt / SSR 等需要 Node 进程的前端选择“仓库 Dockerfile”，由项目定义运行命令和端口。静态前端不注入 Java、SkyWalking 或 Spring Nacos 配置；后端仍可配置 Nacos。前端的开发 / 测试编译参数放在构建命令或项目环境文件里，容器运行时变量不会自动写入已编译的静态资源。

新建向导切换前后端时保留两套构建草稿。已创建应用的“发布配置”可继续编辑 Node、包管理器、依赖安装命令、构建命令、产物目录和 Nginx 配置；保存时同时同步 Jenkinsfile 和 Jenkins 参数默认值，下一次源码构建生效。创建时选定的应用类型不在此直接转换。旧的 Dockerfile 流水线不自动增添 Node 阶段，仍按已有构建流程维护。

新应用使用 `k3s-ops.io/application-type` 明确标识前端 / 后端，Jenkins 按所选类型生成 FE / BE 后缀，应用详情也优先读取这个标识。既有任务未登记类型时保持原有命名和兼容识别规则。

生成的流水线固定 Git 仓库、业务、镜像仓库、集群和命名空间。运行参数支持构建并发布、仅构建推送、发布已有镜像。分支和镜像参数再次校验，防止命令插入与跨仓库部署。镜像标签形如 `b<构建号>-<命名空间>-<构建开始时间>-<提交前12位>`，包含环境与代码版本；例如开发环境标签带 `-dev-`，测试环境标签带 `-test-b-`。推送后解析 sha256 摘要并按摘要部署。

Jenkins 归档 `k3s-ops-release.json`，记录代码提交、分支、镜像标签、摘要和平台任务编号。平台仅接受匹配本次构建号、任务、业务仓库及分支的构建记录，然后独立检查工作负载的摘要、全部副本和访问资源。镜像记录尚未同步时持续核对，不重复触发构建。

服务器通过 `K3SOPS_APPBUILD_PROFILES` 配置业务构建连接，键为业务 ID。每项包含：

```json
{
  "gitCredential": "existing-jenkins-git-credential-id",
  "gitPrefixes": ["https://git.example.com/gold/"],
  "registryPrefix": "registry.example.com/shopapp",
  "namespaces": ["test-b", "dev"],
  "mavenSettings": "/data/maven/settings.xml",
  "mavenCache": "/data/jenkins-maven-repo/k3s-ops-gold",
  "imagePullSecret": "harbor-k3sops-shopapp-pull"
}
```

Git 仓库只能位于该业务允许的地址前缀下，凭据 ID 由服务器持有，表单不能更换凭据或任意指定目标镜像仓库。可选 `registryCredential` 使用 Jenkins 用户名密码凭据临时登录；未配置时沿用现有 Jenkins 构建机的 Docker 登录配置。Maven 模板沿用现有 Maven settings，并按业务隔离构建缓存。

私有 Harbor 项目使用专属的项目级只读机器人与命名空间镜像拉取 Secret。平台自动关联本业务配置的 Secret，不把凭据内容交给浏览器、构建记录或任务参数。既有工作负载与旧的拉取 Secret 保持不变。Jenkins 集群部署凭据仍按部署命名空间单独配置。


产物路径和 Maven settings 均为可选配置。Jenkins 未导出空环境变量时，仍会自动筛选唯一可执行 Jar；匹配到多个或没有产物时会明确失败，不会随意选取模块。指定路径后仍须通过可执行 Jar 检查。

`RELEASE_ID` 由平台触发时保持平台任务编号；直接在 Jenkins 使用默认参数运行时自动生成 `jenkins-<构建号>-<时间>`，不要求手工填写。镜像记录脚本也兼容该参数被 Jenkins 省略的情况。已有镜像发布允许没有本次源码提交，源码构建允许没有手填镜像地址；镜像摘要、仓库、分支或镜像版本等必需数据缺失时明确失败，不会保存不完整记录。

业务应用目录同时合并工作负载和持久化的应用创建记录。构建失败、尚无 Pod 的应用保留为“创建失败”；仅生成流水线显示“待首次部署”，执行中显示“创建中”。进入详情可查看原任务和 Jenkins，失败任务支持按原配置重试。集群出现同一命名空间、类型、名称的工作负载后自动合并为运行实例，不重复展示。命名空间读取失败时显示“运行状态未获取”，不会当作应用未部署或健康。

Pod 就绪后仍会保留本次创建任务的运行验证状态；Nacos 注册等核对尚未完成时显示“部署验证中”，核对失败显示“运行验证失败”。构建成功、资源存在和应用运行验证是分别确认的结果。

预览会验证字段、权限、资源归属、构建连接和 Jenkinsfile 语法；仓库、分支、Dockerfile / pom.xml 是否存在由 Jenkins 检出阶段核对。部署前执行服务端 dry-run，完成后验证镜像摘要与副本。仅生成流水线时不构建或部署；`CHECK_ONLY` 会检出与预检，但不构建、推送或部署。
