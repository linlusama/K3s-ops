package auth

import (
	"fmt"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Capability struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Pages []string `json:"pages,omitempty"`
}
type RoleDefinition struct {
	ID          Role       `yaml:"id" json:"id"`
	Name        string     `yaml:"name" json:"name"`
	Permissions []string   `yaml:"permissions" json:"permissions"`
	Builtin     bool       `yaml:"-" json:"builtin"`
	Scope       *DataScope `yaml:"scope,omitempty" json:"scope,omitempty"`
}

var PageNames = map[string]string{"overview": "值班概览", "applications": "业务应用", "operations": "变更任务", "entries": "资源入口", "environments": "环境与空间", "workloads": "工作负载", "nodes": "节点与容量", "network": "网络与入口", "ingresses": "网关路由", "storage": "存储与数据", "config": "配置中心 · 集群配置与凭据", "nacos": "配置中心 · 业务配置", "observability": "观测与告警", "settings": "平台设置", "search": "全局搜索", "access": "账号与角色"}
var Actions = []Capability{
	{"entries.write", "编辑服务目录名称、归属与分类", []string{"entries"}},
	{"applications.stop", "停止与恢复应用全部 Pod", []string{"applications", "workloads"}},
	{"release-records.read", "查看发布单（含服务器 / Docker 发布）", []string{"operations", "applications"}},
	{"release-records.write", "填写发布单与关联 Jenkins 构建", []string{"operations", "applications"}},
	{"pods.delete", "删除失败的应用 Pod", []string{"applications", "workloads"}},
	{"pods.restart", "逐个重启应用 Pod", []string{"applications", "workloads"}},
	{"applications.migrate", "迁移应用资源名称", []string{"applications"}},
	{"applications.rename", "修改应用业务名称", []string{"applications"}},
	{"applications.delete", "删除应用与专属访问入口", []string{"applications"}},
	{"ingress.write", "配置与删除网关 Ingress 路由", []string{"ingresses"}},
	{"applications.create", "创建应用与生成 Jenkins 流水线", []string{"applications"}},
	{"applications.configure", "编辑应用发布、访问与 Nacos 配置", []string{"applications"}},
	{"logs.read", "查看容器日志", []string{"applications", "workloads", "overview", "observability"}},
	{"config.read", "查看配置内容", []string{"config", "applications"}},
	{"secrets.read", "查看密钥详情", []string{"config"}},
	{"secrets.reveal", "复制密钥与敏感配置明文", []string{"config", "applications"}},
	{"nacos.read", "查看 Nacos 配置内容", []string{"nacos"}},
	{"audit.read", "查看审计记录", []string{"operations"}},
	{"jenkins.read", "查看流水线与镜像", []string{"applications", "operations", "overview", "entries", "settings"}},
	{"jenkins.trigger", "发布应用", []string{"applications"}},
	{"jenkins.rollback", "选择版本回滚", []string{"applications"}},
	{"scale.plan", "生成扩缩容方案", []string{"workloads"}},
	{"scale.execute", "执行扩缩容", []string{"workloads"}},
	{"sts.maintain", "重启有状态服务", []string{"workloads"}},
	{"config.write", "修改 ConfigMap", []string{"config"}},
	{"nacos.write", "发布 Nacos 配置", []string{"nacos"}},
	{"env.plan", "生成环境方案", []string{"environments"}},
	{"env.write", "创建、编辑与冻结环境及命名空间", []string{"environments"}},
	{"node.write", "封锁、排空与退役节点", []string{"nodes"}},
	{"node.join", "新增节点", []string{"nodes"}},
	{"catalog.write", "调整业务分组与维护服务台账", []string{"settings", "applications"}},
	{"job.control", "取消、重试与回退任务", []string{"operations"}},
	{"approve", "审批任务", []string{"operations"}},
}

func Capabilities() []Capability {
	out := []Capability{}
	for p, n := range PageNames {
		if p != "access" {
			out = append(out, Capability{"page." + p, n, nil})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return append(out, Actions...)
}
func builtinRoles() map[Role]RoleDefinition {
	out := map[Role]RoleDefinition{}
	for _, id := range []Role{RoleAdmin, RoleOperator, RoleViewer} {
		p := []string{}
		for k := range PageNames {
			if k != "access" || id == RoleAdmin {
				p = append(p, "page."+k)
			}
		}
		for _, v := range rolePerms[id] {
			p = append(p, string(v))
		}
		p = append(p, "logs.read", "config.read", "secrets.read", "nacos.read", "audit.read", "jenkins.read")
		if id != RoleViewer {
			p = append(p, "jenkins.rollback", "nacos.write")
		}
		if id == RoleAdmin {
			p = append(p, "entries.write", "release-records.read", "release-records.write", "access.manage", "applications.stop", "applications.rename", "applications.migrate", "applications.delete", "applications.create", "applications.configure", "ingress.write", "pods.delete", "pods.restart", "secrets.reveal")
		}
		unique := map[string]bool{}
		for _, v := range p {
			unique[v] = true
		}
		p = nil
		for v := range unique {
			p = append(p, v)
		}
		sort.Strings(p)
		out[id] = RoleDefinition{ID: id, Name: RoleText(id), Permissions: p, Builtin: true}
	}
	return out
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,63}$`)

func validateRole(r RoleDefinition) error {
	if err := validateScope(r.Scope); err != nil {
		return err
	}
	if !identifier.MatchString(string(r.ID)) || strings.TrimSpace(r.Name) == "" || len(r.Name) > 100 {
		return fmt.Errorf("角色标识或名称无效")
	}
	known := map[string]bool{"mcp.access": true} // Accept older persisted role definitions.
	for _, p := range Capabilities() {
		known[p.ID] = true
	}
	seen := map[string]bool{}
	for _, p := range r.Permissions {
		if !known[p] || seen[p] {
			return fmt.Errorf("无效或重复权限 %s", p)
		}
		seen[p] = true
	}
	for _, a := range Actions {
		if !seen[a.ID] {
			continue
		}
		allowed := false
		for _, p := range a.Pages {
			if seen["page."+p] {
				allowed = true
			}
		}
		if !allowed {
			return fmt.Errorf("权限 %s 需要至少一个关联页面", a.Name)
		}
	}
	for action, deps := range map[string][]string{"release-records.write": {"release-records.read"}, "applications.configure": {"jenkins.read", "jenkins.trigger"}, "applications.create": {"jenkins.read", "jenkins.trigger"}, "jenkins.trigger": {"jenkins.read"}, "jenkins.rollback": {"jenkins.read"}, "config.write": {"config.read"}, "nacos.write": {"nacos.read"}, "scale.execute": {"scale.plan"}, "secrets.reveal": {"secrets.read"}} {
		if seen[action] {
			for _, dep := range deps {
				if !seen[dep] {
					return fmt.Errorf("权限 %s 需要 %s", action, dep)
				}
			}
		}
	}
	return nil
}
func (s *Store) Permissions(username string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.permissionsLocked(username)
}
func (s *Store) permissionsLocked(username string) []string {
	u, ok := s.users[username]
	if !ok || u.Disabled {
		return []string{}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, id := range u.RoleIDs() {
		r, exists := s.roles[id]
		if !exists {
			continue
		}
		for _, p := range r.Permissions {
			if (!r.Scope.Restricted() || !GlobalOnly(p)) && !seen[p] {
				out = append(out, p)
				seen[p] = true
			}
		}
	}
	sort.Strings(out)
	return out
}
func (s *Store) Can(username, p string) bool {
	for _, v := range s.Permissions(username) {
		if p == v {
			return true
		}
	}
	return false
}
func (s *Store) Users() []User {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []User{}
	for _, u := range s.users {
		u = cloneUser(u)
		u.PasswordHash = ""
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}
func (s *Store) Roles() []RoleDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []RoleDefinition{}
	for _, r := range s.roles {
		r.Permissions = append([]string{}, r.Permissions...)
		r.Scope = r.Scope.Clone()
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (s *Store) persist(users map[string]User, roles map[Role]RoleDefinition) error {
	af := accountsFile{}
	for _, u := range users {
		af.Users = append(af.Users, u)
	}
	for _, r := range roles {
		if !r.Builtin {
			af.Roles = append(af.Roles, r)
		}
	}
	sort.Slice(af.Users, func(i, j int) bool { return af.Users[i].Username < af.Users[j].Username })
	sort.Slice(af.Roles, func(i, j int) bool { return af.Roles[i].ID < af.Roles[j].ID })
	b, e := yaml.Marshal(af)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(s.path), ".accounts-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), s.path)
	}
	return e
}
func (s *Store) PutUser(actor string, u User, password string, create bool) error {
	if u.Roles == nil && u.Role == "" {
		return fmt.Errorf("请至少关联一个角色")
	}
	if !identifier.MatchString(u.Username) || len(u.DisplayName) > 100 {
		return fmt.Errorf("账号为 2–64 位字母、数字、点、横线或下划线")
	}
	hash := ""
	if password != "" {
		if len(password) < 12 || len(password) > 72 {
			return fmt.Errorf("密码须为 12–72 字节")
		}
		b, e := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if e != nil {
			return e
		}
		hash = string(b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.users[u.Username]
	if exists == create {
		return fmt.Errorf("账号已存在或不存在")
	}
	// An older, still-open account editor only sends the primary role. Saving
	// a name/password there must not silently drop secondary assignments.
	if exists && u.Roles == nil && len(old.RoleIDs()) > 1 {
		if u.Role != old.Role {
			return fmt.Errorf("此账号已关联多个角色，请刷新页面后使用角色多选编辑")
		}
		u.Roles = old.RoleIDs()
	}
	var roleErr error
	u, roleErr = normalizeUserRoles(u, s.roles)
	if roleErr != nil {
		return roleErr
	}
	if !exists && hash == "" {
		return fmt.Errorf("新账号必须设置密码")
	}
	if actor == u.Username && (u.Disabled || !u.HasRole(RoleAdmin)) {
		return fmt.Errorf("不能停用或降权当前管理员")
	}
	if hash == "" {
		hash = old.PasswordHash
	}
	// IDs and credential generations are server-owned, never copied from input.
	u.ID, u.TokenEpoch = old.ID, old.TokenEpoch
	if !exists || u.ID == "" {
		value, err := newToken()
		if err != nil {
			return err
		}
		u.ID = "usr_" + value[:24]
	}
	if !exists || u.TokenEpoch == "" || u.Disabled && !old.Disabled || hash != old.PasswordHash {
		value, err := newToken()
		if err != nil {
			return err
		}
		u.TokenEpoch = value[:24]
	}
	u.PasswordHash = hash
	users := map[string]User{}
	for k, v := range s.users {
		users[k] = v
	}
	users[u.Username] = u
	admins := 0
	for _, v := range users {
		if v.HasRole(RoleAdmin) && !v.Disabled {
			admins++
		}
	}
	if admins == 0 {
		return fmt.Errorf("必须保留至少一个启用的管理员")
	}
	if e := s.persist(users, s.roles); e != nil {
		return e
	}
	s.users = users
	for t, v := range s.sessions {
		if v.user.Username == u.Username && (u.Disabled || accountVersion(old) != accountVersion(u)) {
			delete(s.sessions, t)
		}
	}
	// The authoritative account version already invalidates old disk entries
	// after a password/role change, even if this cleanup write must be retried.
	_ = s.persistSessionsLocked()
	return nil
}
func (s *Store) DeleteUser(actor, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if actor == name {
		return fmt.Errorf("不能删除当前账号")
	}
	if _, ok := s.users[name]; !ok {
		return fmt.Errorf("账号不存在")
	}
	users := map[string]User{}
	admins := 0
	for k, v := range s.users {
		if k != name {
			users[k] = v
			if v.HasRole(RoleAdmin) && !v.Disabled {
				admins++
			}
		}
	}
	if admins == 0 {
		return fmt.Errorf("必须保留管理员")
	}
	if e := s.persist(users, s.roles); e != nil {
		return e
	}
	s.users = users
	for t, v := range s.sessions {
		if v.user.Username == name {
			delete(s.sessions, t)
		}
	}
	_ = s.persistSessionsLocked()
	return nil
}
func (s *Store) PutRole(r RoleDefinition, create bool) error {
	if e := validateRole(r); e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.roles[r.ID]
	if exists == create || old.Builtin {
		return fmt.Errorf("角色已存在、不存在或为内置角色")
	}
	roles := map[Role]RoleDefinition{}
	for k, v := range s.roles {
		roles[k] = v
	}
	r.Builtin = false
	r.Scope = r.Scope.Clone()
	r.Permissions = append([]string{}, r.Permissions...)
	roles[r.ID] = r
	if e := s.persist(s.users, roles); e != nil {
		return e
	}
	s.roles = roles
	return nil
}
func (s *Store) DeleteRole(id Role) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.roles[id]
	if !ok || r.Builtin {
		return fmt.Errorf("不能删除该角色")
	}
	for _, u := range s.users {
		if u.HasRole(id) {
			return fmt.Errorf("角色仍有账号使用，请先调整账号角色")
		}
	}
	roles := map[Role]RoleDefinition{}
	for k, v := range s.roles {
		if k != id {
			roles[k] = v
		}
	}
	if e := s.persist(s.users, roles); e != nil {
		return e
	}
	s.roles = roles
	return nil
}

func (s *Store) RoleName(id Role) string { s.mu.Lock(); defer s.mu.Unlock(); return s.roles[id].Name }
