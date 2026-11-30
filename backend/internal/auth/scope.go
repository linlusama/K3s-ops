package auth

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// A missing scope preserves legacy roles. Explicit empty selections grant no data.
type DataScope struct {
	AllBusinesses    bool     `yaml:"allBusinesses" json:"allBusinesses"`
	Businesses       []string `yaml:"businesses" json:"businesses"`
	AllNamespaces    bool     `yaml:"allNamespaces" json:"allNamespaces"`
	Namespaces       []string `yaml:"namespaces" json:"namespaces"`
	ApplicationTypes []string `yaml:"applicationTypes,omitempty" json:"applicationTypes,omitempty"`
	// Derived scopes preserve role boundaries. Clients may not submit these in roles or token ceilings.
	AnyOf []*DataScope `yaml:"-" json:"anyOf,omitempty"`
	AllOf []*DataScope `yaml:"-" json:"allOf,omitempty"`
}

func (d *DataScope) Restricted() bool {
	if d == nil {
		return false
	}
	if len(d.AnyOf) > 0 {
		for _, scope := range d.AnyOf {
			if !scope.Restricted() {
				return false
			}
		}
		return true
	}
	if len(d.AllOf) > 0 {
		for _, scope := range d.AllOf {
			if scope.Restricted() {
				return true
			}
		}
		return false
	}
	return !d.AllBusinesses || !d.AllNamespaces || len(d.ApplicationTypes) > 0
}
func (d *DataScope) Clone() *DataScope {
	if d == nil {
		return nil
	}
	v := *d
	v.Businesses = append([]string{}, d.Businesses...)
	v.Namespaces = append([]string{}, d.Namespaces...)
	v.ApplicationTypes = append([]string(nil), d.ApplicationTypes...)
	v.AnyOf = nil
	for _, scope := range d.AnyOf {
		v.AnyOf = append(v.AnyOf, scope.Clone())
	}
	v.AllOf = nil
	for _, scope := range d.AllOf {
		v.AllOf = append(v.AllOf, scope.Clone())
	}
	return &v
}
func contains(v []string, x string) bool {
	for _, s := range v {
		if s == x {
			return true
		}
	}
	return false
}
func (d *DataScope) AllowsNamespace(ns string) bool {
	if d != nil && len(d.AnyOf) > 0 {
		for _, scope := range d.AnyOf {
			if scope.AllowsNamespace(ns) {
				return true
			}
		}
		return false
	}
	if d != nil && len(d.AllOf) > 0 {
		for _, scope := range d.AllOf {
			if !scope.AllowsNamespace(ns) {
				return false
			}
		}
		return true
	}
	return d == nil || d.AllNamespaces || contains(d.Namespaces, ns)
}
func (d *DataScope) AllowsBusiness(b string) bool {
	if d != nil && len(d.AnyOf) > 0 {
		for _, scope := range d.AnyOf {
			if scope.AllowsBusiness(b) {
				return true
			}
		}
		return false
	}
	if d != nil && len(d.AllOf) > 0 {
		for _, scope := range d.AllOf {
			if !scope.AllowsBusiness(b) {
				return false
			}
		}
		return true
	}
	return d == nil || d.AllBusinesses || contains(d.Businesses, b)
}

// Allows keeps namespace and business in the same grant, avoiding a Cartesian
// product when a member has different roles in different environments.
func (d *DataScope) Allows(ns, business string) bool {
	return d.AllowsApplication(ns, business, "")
}

// An unspecified application type cannot satisfy a type-restricted grant.
// Namespace, business and application type must belong to the same role.
func (d *DataScope) AllowsApplication(ns, business, applicationType string) bool {
	if d == nil {
		return true
	}
	if len(d.AnyOf) > 0 {
		for _, scope := range d.AnyOf {
			if scope.AllowsApplication(ns, business, applicationType) {
				return true
			}
		}
		return false
	}
	if len(d.AllOf) > 0 {
		for _, scope := range d.AllOf {
			if !scope.AllowsApplication(ns, business, applicationType) {
				return false
			}
		}
		return true
	}
	return d.AllowsNamespace(ns) && d.AllowsBusiness(business) && (len(d.ApplicationTypes) == 0 || applicationType != "" && contains(d.ApplicationTypes, applicationType))
}

func (d *DataScope) AllowsAllBusinesses(ns string) bool {
	return d.allowsAllBusinessesForType(ns, "")
}
func (d *DataScope) allowsAllBusinessesForType(ns, applicationType string) bool {
	if d == nil {
		return true
	}
	if len(d.AnyOf) > 0 {
		for _, scope := range d.AnyOf {
			if scope.allowsAllBusinessesForType(ns, applicationType) {
				return true
			}
		}
		return false
	}
	if len(d.AllOf) > 0 {
		for _, scope := range d.AllOf {
			if !scope.allowsAllBusinessesForType(ns, applicationType) {
				return false
			}
		}
		return true
	}
	return d.AllBusinesses && d.AllowsNamespace(ns) && (len(d.ApplicationTypes) == 0 || applicationType != "" && contains(d.ApplicationTypes, applicationType))
}
func (d *DataScope) allowsAllNamespaces(business string) bool {
	return d.allowsAllNamespacesForType(business, "")
}
func (d *DataScope) allowsAllNamespacesForType(business, applicationType string) bool {
	if d == nil {
		return true
	}
	if len(d.AnyOf) > 0 {
		for _, scope := range d.AnyOf {
			if scope.allowsAllNamespacesForType(business, applicationType) {
				return true
			}
		}
		return false
	}
	if len(d.AllOf) > 0 {
		for _, scope := range d.AllOf {
			if !scope.allowsAllNamespacesForType(business, applicationType) {
				return false
			}
		}
		return true
	}
	return d.AllNamespaces && d.AllowsBusiness(business) && (len(d.ApplicationTypes) == 0 || applicationType != "" && contains(d.ApplicationTypes, applicationType))
}

func (d *DataScope) allowsAllForType(applicationType string) bool {
	if d == nil {
		return true
	}
	if len(d.AnyOf) > 0 {
		for _, scope := range d.AnyOf {
			if scope.allowsAllForType(applicationType) {
				return true
			}
		}
		return false
	}
	if len(d.AllOf) > 0 {
		for _, scope := range d.AllOf {
			if !scope.allowsAllForType(applicationType) {
				return false
			}
		}
		return true
	}
	return d.AllBusinesses && d.AllNamespaces && (len(d.ApplicationTypes) == 0 || contains(d.ApplicationTypes, applicationType))
}

// Covers validates a rectangular token ceiling against the exact combined grant.
func (d *DataScope) Covers(requested *DataScope) bool {
	if !requested.Restricted() {
		return !d.Restricted()
	}
	types := requested.ApplicationTypes
	if len(types) == 0 {
		types = []string{"frontend", "backend", "unknown"}
	}
	for _, applicationType := range types {
		if requested.AllBusinesses && requested.AllNamespaces {
			if !d.allowsAllForType(applicationType) {
				return false
			}
			continue
		}
		if requested.AllBusinesses {
			for _, ns := range requested.Namespaces {
				if !d.allowsAllBusinessesForType(ns, applicationType) {
					return false
				}
			}
			continue
		}
		if requested.AllNamespaces {
			for _, business := range requested.Businesses {
				if !d.allowsAllNamespacesForType(business, applicationType) {
					return false
				}
			}
			continue
		}
		for _, ns := range requested.Namespaces {
			for _, business := range requested.Businesses {
				if !d.AllowsApplication(ns, business, applicationType) {
					return false
				}
			}
		}
	}
	return true
}

func combineScopes(union bool, scopes ...*DataScope) *DataScope {
	unique := []*DataScope{}
	seen := map[string]bool{}
	for _, scope := range scopes {
		if !scope.Restricted() {
			if union {
				return nil
			}
			continue
		}
		encoded, _ := json.Marshal(scope)
		key := string(encoded)
		if !seen[key] {
			unique = append(unique, scope.Clone())
			seen[key] = true
		}
	}
	if len(unique) == 0 {
		if union {
			return &DataScope{}
		}
		return nil
	}
	if len(unique) == 1 {
		return unique[0]
	}
	out := &DataScope{AllBusinesses: !union, AllNamespaces: !union, Businesses: []string{}, Namespaces: []string{}}
	businesses, namespaces := map[string]bool{}, map[string]bool{}
	for _, scope := range unique {
		if union {
			out.AllBusinesses = out.AllBusinesses || scope.AllBusinesses
			out.AllNamespaces = out.AllNamespaces || scope.AllNamespaces
		} else {
			out.AllBusinesses = out.AllBusinesses && scope.AllBusinesses
			out.AllNamespaces = out.AllNamespaces && scope.AllNamespaces
		}
		for _, value := range scope.Businesses {
			businesses[value] = true
		}
		for _, value := range scope.Namespaces {
			namespaces[value] = true
		}
	}
	for value := range businesses {
		allowed := union
		if !union {
			allowed = true
			for _, scope := range unique {
				allowed = allowed && scope.AllowsBusiness(value)
			}
		}
		if allowed {
			out.Businesses = append(out.Businesses, value)
		}
	}
	for value := range namespaces {
		allowed := union
		if !union {
			allowed = true
			for _, scope := range unique {
				allowed = allowed && scope.AllowsNamespace(value)
			}
		}
		if allowed {
			out.Namespaces = append(out.Namespaces, value)
		}
	}
	sort.Strings(out.Businesses)
	sort.Strings(out.Namespaces)
	if union {
		out.AnyOf = unique
	} else {
		out.AllOf = unique
	}
	return out
}
func validateScope(d *DataScope) error {
	if d == nil {
		return nil
	}
	if len(d.AnyOf) > 0 || len(d.AllOf) > 0 {
		return fmt.Errorf("角色和 Token 只接受业务、命名空间和应用类型范围；组合范围由系统计算")
	}
	seenTypes := map[string]bool{}
	for _, t := range d.ApplicationTypes {
		if t != "frontend" && t != "backend" || seenTypes[t] {
			return fmt.Errorf("应用类型只能选择前端或后端，且不能重复")
		}
		seenTypes[t] = true
	}
	nsRE := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	businessRE := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	for _, group := range []struct {
		values []string
		valid  *regexp.Regexp
	}{{d.Namespaces, nsRE}, {d.Businesses, businessRE}} {
		if len(group.values) > 500 {
			return fmt.Errorf("授权范围最多选择 500 项")
		}
		seen := map[string]bool{}
		for _, v := range group.values {
			if !group.valid.MatchString(v) || seen[v] {
				return fmt.Errorf("授权范围包含无效或重复标识 %q", v)
			}
			seen[v] = true
		}
	}
	return nil
}

// These features cannot be separated safely by workload ownership.
func GlobalOnly(p string) bool {
	switch p {
	case "page.nodes", "page.nacos", "page.settings", "node.write", "node.join", "nacos.read", "nacos.write", "catalog.write", "env.plan", "env.write":
		return true
	}
	return false
}
func (s *Store) Scope(username string) *DataScope {
	return s.ScopeFor(username)
}

func roleHasPermission(r RoleDefinition, p string) bool {
	return (!r.Scope.Restricted() || !GlobalOnly(p)) && contains(r.Permissions, p)
}
func (s *Store) roleScopeLocked(username string, match func(RoleDefinition) bool) *DataScope {
	u, ok := s.users[username]
	if !ok || u.Disabled {
		return &DataScope{}
	}
	grants := []*DataScope{}
	for _, id := range u.RoleIDs() {
		if role, exists := s.roles[id]; exists && match(role) {
			grants = append(grants, role.Scope)
		}
	}
	return combineScopes(true, grants...)
}
func (s *Store) scopeForLocked(username string, permissions ...string) *DataScope {
	if len(permissions) == 0 {
		return s.roleScopeLocked(username, func(RoleDefinition) bool { return true })
	}
	grants := []*DataScope{}
	for _, permission := range permissions {
		if permission != "" {
			grants = append(grants, s.roleScopeLocked(username, func(r RoleDefinition) bool { return roleHasPermission(r, permission) }))
		}
	}
	if len(grants) == 0 {
		return s.roleScopeLocked(username, func(RoleDefinition) bool { return true })
	}
	return combineScopes(false, grants...)
}

// ScopeFor intersects the scope of every required capability. Read-only roles
// cannot widen another role's write access, even when they have global scope.
func (s *Store) ScopeFor(username string, permissions ...string) *DataScope {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scopeForLocked(username, permissions...)
}

func (s *Store) ScopeForAccess(username string, pages []string, permissions ...string) *DataScope {
	s.mu.Lock()
	defer s.mu.Unlock()
	pageScope := s.roleScopeLocked(username, func(r RoleDefinition) bool {
		for _, page := range pages {
			if page == "@authenticated" {
				return true
			}
			if page == "@anypage" {
				for _, p := range r.Permissions {
					if strings.HasPrefix(p, "page.") && roleHasPermission(r, p) {
						return true
					}
				}
			}
			if roleHasPermission(r, "page."+page) {
				return true
			}
		}
		return len(pages) == 0
	})
	return combineScopes(false, pageScope, s.scopeForLocked(username, permissions...))
}
