package auth

// Role 平台角色（设计文档 §8.1 的简化三级；阶段4细分到环境/命名空间）。
type Role string

const (
	RoleAdmin    Role = "admin"    // 全部权限：台账维护、审批、取消任务、环境管理
	RoleOperator Role = "operator" // 受控写：扩缩容、配置变更、发起环境创建
	RoleViewer   Role = "viewer"   // 只读：不能执行任何写操作
)

// Permission 权限点。
type Permission string

const (
	PermRead           Permission = "read"
	PermScalePlan      Permission = "scale.plan"
	PermScaleExecute   Permission = "scale.execute"
	PermConfigWrite    Permission = "config.write"
	PermEnvPlan        Permission = "env.plan"
	PermEnvWrite       Permission = "env.write"
	PermCatalogWrite   Permission = "catalog.write"
	PermApprove        Permission = "approve"
	PermJobControl     Permission = "job.control"     // 取消/重试
	PermNodeWrite      Permission = "node.write"      // cordon/drain/退役（阶段3，仅 admin）
	PermNodeJoin       Permission = "node.join"       // 新主机入群（阶段3，仅 admin）
	PermJenkinsRead    Permission = "jenkins.read"    // Jenkins 状态（阶段4b）
	PermJenkinsTrigger Permission = "jenkins.trigger" // 触发发布（阶段4b）
	PermPodsDelete     Permission = "pods.delete"     // 清理失败的业务 Pod
	PermPodsRestart    Permission = "pods.restart"    // 逐个重启业务 Pod
	PermStsMaintain    Permission = "sts.maintain"    // 有状态服务维护/滚动重启（P7，仅 admin）
)

var rolePerms = map[Role][]Permission{
	RoleAdmin:    {PermRead, PermScalePlan, PermScaleExecute, PermConfigWrite, PermEnvPlan, PermEnvWrite, PermCatalogWrite, PermApprove, PermJobControl, PermNodeWrite, PermNodeJoin, PermJenkinsRead, PermJenkinsTrigger, PermStsMaintain},
	RoleOperator: {PermRead, PermScalePlan, PermScaleExecute, PermConfigWrite, PermEnvPlan, PermJenkinsRead, PermJenkinsTrigger},
	RoleViewer:   {PermRead},
}

// HasPerm 角色是否具备权限点。
func HasPerm(role Role, p Permission) bool {
	if role == "" {
		role = RoleViewer
	}
	for _, x := range rolePerms[role] {
		if x == p {
			return true
		}
	}
	return false
}

// RoleText 角色中文名。
func RoleText(r Role) string {
	switch r {
	case RoleAdmin:
		return "集群管理员"
	case RoleOperator:
		return "发布/操作员"
	default:
		return "观察者"
	}
}
