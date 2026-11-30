package auth

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const AutomationAudience = "ops-automation-v1"
const PersonalTokenPrefix = "ops_pat_"

var ErrPersonalToken = errors.New("个人 Token 无效、已过期或已吊销")
var ErrPersonalStore = errors.New("个人 Token 存储不可用")

var PersonalActions = []string{"applications.read", "logs.read", "config.read", "applications.configure", "pods.restart", "jenkins.read", "jenkins.trigger"}

type ApplicationGrant struct {
	ClusterID string `json:"clusterId"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}
type PersonalLimits struct {
	Clusters     []string           `json:"clusters"`
	Scope        *DataScope         `json:"scope"`
	Applications []ApplicationGrant `json:"applications,omitempty"`
}
type PersonalToken struct {
	ID                    string         `json:"id"`
	OwnerID               string         `json:"ownerId"`
	Username              string         `json:"username"`
	Name                  string         `json:"name"`
	Purpose               string         `json:"purpose"`
	Audience              string         `json:"audience"`
	Actions               []string       `json:"actions"`
	Limits                PersonalLimits `json:"limits"`
	CreatedAt             time.Time      `json:"createdAt"`
	ExpiresAt             time.Time      `json:"expiresAt"`
	RevokedAt             *time.Time     `json:"revokedAt,omitempty"`
	LastUsedAt            *time.Time     `json:"lastUsedAt,omitempty"`
	Status                string         `json:"status,omitempty"`
	InheritWebPermissions bool           `json:"inheritWebPermissions,omitempty"`
}
type personalTokenRecord struct {
	PersonalToken
	SecretHash        string `json:"secretHash"`
	CredentialVersion string `json:"credentialVersion"`
}
type personalTokenFile struct {
	Version int                            `json:"version"`
	Tokens  map[string]personalTokenRecord `json:"tokens"`
}
type CreatePersonalToken struct {
	Name                  string         `json:"name"`
	Purpose               string         `json:"purpose"`
	ExpiresInDays         int            `json:"expiresInDays"`
	Actions               []string       `json:"actions"`
	Limits                PersonalLimits `json:"limits"`
	InheritWebPermissions bool           `json:"inheritWebPermissions,omitempty"`
}
type Principal struct {
	User         User                  `json:"user"`
	Token        PersonalToken         `json:"token"`
	Actions      []string              `json:"actions"`
	RoleScope    *DataScope            `json:"roleScope"`
	ActionScopes map[string]*DataScope `json:"-"`
}

func (p Principal) Can(action string) bool { return slices.Contains(p.Actions, action) }
func (p Principal) Allows(cluster, namespace, business, kind, name string, applicationTypes ...string) bool {
	applicationType := ""
	if len(applicationTypes) > 0 {
		applicationType = applicationTypes[0]
	}
	if !slices.Contains(p.Token.Limits.Clusters, cluster) || !p.RoleScope.AllowsApplication(namespace, business, applicationType) || !p.Token.Limits.Scope.AllowsApplication(namespace, business, applicationType) {
		return false
	}
	if len(p.Token.Limits.Applications) == 0 {
		return true
	}
	return slices.Contains(p.Token.Limits.Applications, ApplicationGrant{cluster, namespace, strings.ToLower(kind), name})
}
func (p Principal) AllowsAction(action, cluster, namespace, business, kind, name string, applicationTypes ...string) bool {
	applicationType := ""
	if len(applicationTypes) > 0 {
		applicationType = applicationTypes[0]
	}
	if !p.Can(action) || !p.Allows(cluster, namespace, business, kind, name, applicationType) {
		return false
	}
	if scope, ok := p.ActionScopes[action]; ok {
		return scope.AllowsApplication(namespace, business, applicationType)
	}
	return true // Compatibility for server-owned principals constructed in tests.
}
func clonePersonal(t PersonalToken) PersonalToken {
	t.Actions = slices.Clone(t.Actions)
	t.Limits.Clusters = slices.Clone(t.Limits.Clusters)
	t.Limits.Scope = t.Limits.Scope.Clone()
	t.Limits.Applications = slices.Clone(t.Limits.Applications)
	if t.LastUsedAt != nil {
		x := *t.LastUsedAt
		t.LastUsedAt = &x
	}
	if t.RevokedAt != nil {
		x := *t.RevokedAt
		t.RevokedAt = &x
	}
	return t
}
func personalVersion(u User) string {
	return tokenDigest(u.ID + "\x00" + u.TokenEpoch + "\x00" + u.PasswordHash)
}

func writePrivateJSON(path string, v any) error {
	data, e := json.Marshal(v)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".credentials-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), path)
	}
	if e == nil {
		if d, err := os.Open(filepath.Dir(path)); err == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	return e
}

// EnablePersonalTokens migrates immutable IDs once and opens hash-only storage.
func (s *Store) EnablePersonalTokens(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if path == "" || s.personalPath != "" {
		return ErrPersonalStore
	}
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return ErrPersonalStore
	}
	if f, e := os.Lstat(path); e == nil {
		if !f.Mode().IsRegular() {
			return ErrPersonalStore
		}
		if e = os.Chmod(path, 0600); e != nil {
			return ErrPersonalStore
		}
	} else if !os.IsNotExist(e) {
		return ErrPersonalStore
	}
	doc := personalTokenFile{Version: 1, Tokens: map[string]personalTokenRecord{}}
	if b, e := os.ReadFile(path); e == nil {
		if json.Unmarshal(b, &doc) != nil || doc.Version != 1 || doc.Tokens == nil {
			return ErrPersonalStore
		}
	} else if !os.IsNotExist(e) {
		return ErrPersonalStore
	}
	for id, row := range doc.Tokens {
		if id != row.ID || !personalIDRE.MatchString(id) || !personalSecretRE.MatchString(row.SecretHash) || row.OwnerID == "" || row.Audience != AutomationAudience || row.Limits.Scope == nil || validateScope(row.Limits.Scope) != nil || len(row.Limits.Clusters) == 0 {
			return ErrPersonalStore
		}
		for _, a := range row.Actions {
			if !slices.Contains(PersonalActions, a) {
				return ErrPersonalStore
			}
		}
	}
	users := map[string]User{}
	changed := false
	ids := map[string]bool{}
	for name, u := range s.users {
		if u.ID == "" {
			v, e := newToken()
			if e != nil {
				return e
			}
			u.ID = "usr_" + v[:24]
			changed = true
		}
		if u.TokenEpoch == "" {
			v, e := newToken()
			if e != nil {
				return e
			}
			u.TokenEpoch = v[:24]
			changed = true
		}
		if ids[u.ID] {
			return fmt.Errorf("账号标识重复")
		}
		ids[u.ID] = true
		users[name] = u
	}
	if changed {
		if e := s.persist(users, s.roles); e != nil {
			return ErrPersonalStore
		}
	}
	if e := writePrivateJSON(path, doc); e != nil {
		return ErrPersonalStore
	}
	s.users = users
	s.personalTokens = doc.Tokens
	s.personalPath = path
	return nil
}
func personalPageAccess(permissions []string) bool {
	for _, permission := range permissions {
		if strings.HasPrefix(permission, "page.") {
			return true
		}
	}
	return false
}

func (s *Store) CanUsePersonal(username string) bool {
	return personalPageAccess(s.Permissions(username))
}

func personalActionPages(action string) []string {
	switch action {
	case "config.read", "applications.configure", "pods.restart":
		return []string{"applications", "workloads"}
	case "jenkins.trigger":
		return []string{"applications"}
	default:
		return []string{"applications", "workloads", "overview", "observability"}
	}
}

func personalActionAllowed(permissions []string, action string) bool {
	if action != "applications.read" && !slices.Contains(permissions, action) {
		return false
	}
	for _, page := range personalActionPages(action) {
		if slices.Contains(permissions, "page."+page) {
			return true
		}
	}
	return false
}

func (s *Store) personalScopeLocked(username, action string) *DataScope {
	read := s.roleScopeLocked(username, func(r RoleDefinition) bool {
		for _, page := range personalActionPages(action) {
			if roleHasPermission(r, "page."+page) {
				return true
			}
		}
		return false
	})
	if action == "applications.read" {
		return read
	}
	return combineScopes(false, read, s.scopeForLocked(username, action))
}
func (s *Store) PersonalActionsFor(username string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	permissions := s.permissionsLocked(username)
	for _, a := range PersonalActions {
		if personalActionAllowed(permissions, a) {
			out = append(out, a)
		}
	}
	return out
}
func (s *Store) UserByID(id string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.ID == id {
			u.PasswordHash = ""
			u.TokenEpoch = ""
			return u, true
		}
	}
	return User{}, false
}
func (s *Store) UserByName(name string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[name]
	u.PasswordHash = ""
	u.TokenEpoch = ""
	return u, ok
}
func (s *Store) CreatePersonal(username string, req CreatePersonalToken) (PersonalToken, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok || u.Disabled || u.ID == "" || s.personalPath == "" {
		return PersonalToken{}, "", ErrPersonalStore
	}
	if strings.TrimSpace(req.Name) == "" || len(req.Name) > 100 || len(req.Purpose) > 300 || strings.ContainsAny(req.Name+req.Purpose, "\r\n\x00") || req.ExpiresInDays < 1 || req.ExpiresInDays > 90 {
		return PersonalToken{}, "", fmt.Errorf("请填写名称和 1–90 天有效期")
	}
	if len(req.Limits.Clusters) == 0 || len(req.Limits.Clusters) > 20 {
		return PersonalToken{}, "", fmt.Errorf("Token 集群范围无效")
	}
	clusters := map[string]bool{}
	for _, id := range req.Limits.Clusters {
		if !identifier.MatchString(id) || clusters[id] {
			return PersonalToken{}, "", fmt.Errorf("集群范围无效")
		}
		clusters[id] = true
	}
	permissions := s.permissionsLocked(username)
	if req.InheritWebPermissions {
		if !personalPageAccess(permissions) {
			return PersonalToken{}, "", fmt.Errorf("当前账号没有已授权的业务页面")
		}
		if len(req.Actions) > 0 || req.Limits.Scope != nil || len(req.Limits.Applications) > 0 {
			return PersonalToken{}, "", fmt.Errorf("跟随网页权限时请勿同时指定自定义范围")
		}
		// Keep the token store readable by a previous server during rollback.
		// Empty Actions prevents a legacy server from treating this as a scoped grant.
		req.Limits.Scope = &DataScope{AllNamespaces: true, AllBusinesses: true}
	} else if err := s.validateScopedPersonal(username, req, permissions, clusters); err != nil {
		return PersonalToken{}, "", err
	}
	active := 0
	for _, t := range s.personalTokens {
		if t.OwnerID == u.ID && t.CredentialVersion == personalVersion(u) && t.RevokedAt == nil && s.now().Before(t.ExpiresAt) {
			active++
		}
	}
	if active >= 20 {
		return PersonalToken{}, "", fmt.Errorf("有效 Token 最多 20 个，请先吊销旧 Token")
	}
	selector, e := newToken()
	if e != nil {
		return PersonalToken{}, "", e
	}
	secret, e := newToken()
	if e != nil {
		return PersonalToken{}, "", e
	}
	id := selector[:24]
	t := clonePersonal(PersonalToken{
		ID: id, OwnerID: u.ID, Username: username, Name: strings.TrimSpace(req.Name), Purpose: strings.TrimSpace(req.Purpose),
		Audience: AutomationAudience, Actions: req.Actions, Limits: req.Limits, InheritWebPermissions: req.InheritWebPermissions,
		CreatedAt: s.now(), ExpiresAt: s.now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour), Status: "active",
	})
	next := copyPersonalRecords(s.personalTokens)
	next[id] = personalTokenRecord{PersonalToken: t, SecretHash: tokenDigest(secret), CredentialVersion: personalVersion(u)}
	if e = writePrivateJSON(s.personalPath, personalTokenFile{1, next}); e != nil {
		return PersonalToken{}, "", ErrPersonalStore
	}
	s.personalTokens = next
	return clonePersonal(t), PersonalTokenPrefix + id + "_" + secret, nil
}

func (s *Store) validateScopedPersonal(username string, req CreatePersonalToken, permissions []string, clusters map[string]bool) error {
	if len(req.Actions) == 0 || len(req.Actions) > len(PersonalActions) {
		return fmt.Errorf("请选择 Token 权限")
	}
	seen := map[string]bool{}
	for _, a := range req.Actions {
		if seen[a] || !slices.Contains(PersonalActions, a) || !personalActionAllowed(permissions, a) {
			return fmt.Errorf("Token 动作超出当前账号权限")
		}
		seen[a] = true
	}
	if !seen["applications.read"] {
		return fmt.Errorf("Token 必须包含应用读取权限")
	}
	if seen["jenkins.trigger"] && !seen["jenkins.read"] {
		return fmt.Errorf("发布与回滚需要流水线读取权限")
	}
	if seen["applications.configure"] && (!seen["config.read"] || !seen["pods.restart"]) {
		return fmt.Errorf("环境变量修改需要同时选择配置读取和滚动重启权限")
	}
	if req.Limits.Scope == nil || validateScope(req.Limits.Scope) != nil || len(req.Limits.Applications) > 100 {
		return fmt.Errorf("Token 资源范围无效")
	}
	grant := s.personalScopeLocked(username, "applications.read")
	limit := req.Limits.Scope
	if !limit.AllNamespaces && len(limit.Namespaces) == 0 || !limit.AllBusinesses && len(limit.Businesses) == 0 {
		return fmt.Errorf("请至少选择一个命名空间和业务范围")
	}
	if !grant.Covers(limit) {
		return fmt.Errorf("Token 范围超出角色授权的业务与命名空间组合")
	}
	for _, app := range req.Limits.Applications {
		if !clusters[app.ClusterID] || !limit.AllowsNamespace(app.Namespace) || app.Name == "" || (app.Kind != "deployment" && app.Kind != "statefulset") {
			return fmt.Errorf("应用白名单无效")
		}
	}
	return nil
}
func copyPersonalRecords(in map[string]personalTokenRecord) map[string]personalTokenRecord {
	out := make(map[string]personalTokenRecord, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

var personalSecretRE = regexp.MustCompile(`^[a-f0-9]{64}$`)
var personalIDRE = regexp.MustCompile(`^[a-f0-9]{24}$`)

func (s *Store) ValidatePersonal(raw string) (Principal, error) {
	rest, ok := strings.CutPrefix(raw, PersonalTokenPrefix)
	id, secret, found := strings.Cut(rest, "_")
	if !ok || !found || !personalIDRE.MatchString(id) || !personalSecretRE.MatchString(secret) {
		return Principal{}, ErrPersonalToken
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.personalTokens[id]
	if !ok || subtle.ConstantTimeCompare([]byte(t.SecretHash), []byte(tokenDigest(secret))) != 1 {
		return Principal{}, ErrPersonalToken
	}
	return s.personalPrincipalLocked(t, true)
}

// RevalidatePersonal is for persisted, server-owned tasks, never client-supplied IDs.
func (s *Store) RevalidatePersonal(id, ownerID string) (Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.personalTokens[id]
	if !ok || t.OwnerID != ownerID {
		return Principal{}, ErrPersonalToken
	}
	return s.personalPrincipalLocked(t, false)
}
func (s *Store) personalPrincipalLocked(t personalTokenRecord, touch bool) (Principal, error) {
	u, ok := s.users[t.Username]
	if !ok || u.Disabled || u.ID != t.OwnerID || personalVersion(u) != t.CredentialVersion || t.RevokedAt != nil || !s.now().Before(t.ExpiresAt) || t.Audience != AutomationAudience {
		return Principal{}, ErrPersonalToken
	}
	actions := []string{}
	permissions := s.permissionsLocked(u.Username)
	selected := t.Actions
	if t.InheritWebPermissions {
		if !personalPageAccess(permissions) {
			return Principal{}, ErrPersonalToken
		}
		selected = PersonalActions
	}
	for _, a := range selected {
		if personalActionAllowed(permissions, a) {
			actions = append(actions, a)
		}
	}
	if !t.InheritWebPermissions && !slices.Contains(actions, "applications.read") {
		return Principal{}, ErrPersonalToken
	}
	if touch && (t.LastUsedAt == nil || s.now().Sub(*t.LastUsedAt) > time.Minute) {
		now := s.now()
		t.LastUsedAt = &now
		next := copyPersonalRecords(s.personalTokens)
		next[t.ID] = t
		if e := writePrivateJSON(s.personalPath, personalTokenFile{1, next}); e != nil {
			return Principal{}, ErrPersonalStore
		}
		s.personalTokens = next
	}
	u = cloneUser(u)
	u.PasswordHash = ""
	u.TokenEpoch = ""
	scopes := map[string]*DataScope{}
	for _, action := range actions {
		scopes[action] = s.personalScopeLocked(u.Username, action)
	}
	return Principal{User: u, Token: clonePersonal(t.PersonalToken), Actions: actions, RoleScope: s.personalScopeLocked(u.Username, "applications.read"), ActionScopes: scopes}, nil
}
func (s *Store) ListPersonal(ownerID string) []PersonalToken {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PersonalToken{}
	for _, row := range s.personalTokens {
		if row.OwnerID != ownerID {
			continue
		}
		t := clonePersonal(row.PersonalToken)
		t.Status = "active"
		u, ok := s.users[t.Username]
		if t.RevokedAt != nil {
			t.Status = "revoked"
		} else if !s.now().Before(t.ExpiresAt) {
			t.Status = "expired"
		} else if !ok || u.Disabled || u.ID != t.OwnerID || personalVersion(u) != row.CredentialVersion {
			t.Status = "account-changed"
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func (s *Store) RevokePersonal(id, ownerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.personalTokens[id]
	if !ok || t.OwnerID != ownerID {
		return ErrPersonalToken
	}
	if t.RevokedAt != nil {
		return nil
	}
	now := s.now()
	t.RevokedAt = &now
	next := copyPersonalRecords(s.personalTokens)
	next[id] = t
	if e := writePrivateJSON(s.personalPath, personalTokenFile{1, next}); e != nil {
		return ErrPersonalStore
	}
	s.personalTokens = next
	return nil
}
