package auth

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// RoleIDs accepts legacy single-role accounts and returns a stable role set.
// Role remains a compatibility field, never the source of effective permissions.
func (u User) RoleIDs() []Role {
	ids := slices.Clone(u.Roles)
	if len(ids) == 0 {
		id := u.Role
		if id == "" {
			id = RoleViewer
		}
		ids = []Role{id}
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i] == RoleAdmin || ids[j] == RoleAdmin {
			return ids[i] == RoleAdmin && ids[j] != RoleAdmin
		}
		return ids[i] < ids[j]
	})
	return slices.Compact(ids)
}

func (u User) HasRole(id Role) bool { return slices.Contains(u.RoleIDs(), id) }
func cloneUser(u User) User         { u.Roles = slices.Clone(u.Roles); return u }

func normalizeUserRoles(u User, defined map[Role]RoleDefinition) (User, error) {
	if u.Roles != nil && len(u.Roles) == 0 {
		return u, fmt.Errorf("请至少关联一个角色")
	}
	if len(u.Roles) > 32 {
		return u, fmt.Errorf("每个账号最多关联 32 个角色")
	}
	seen := map[Role]bool{}
	for _, id := range u.Roles {
		if seen[id] {
			return u, fmt.Errorf("不能重复关联角色 %q", id)
		}
		seen[id] = true
	}
	ids := u.RoleIDs()
	for _, id := range ids {
		if _, ok := defined[id]; !ok {
			return u, fmt.Errorf("角色 %q 不存在", id)
		}
	}
	u.Roles, u.Role = ids, ids[0]
	return u, nil
}

func (s *Store) UserRoles(username string) []Role {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.users[username]; ok && !u.Disabled {
		return u.RoleIDs()
	}
	return []Role{}
}

func (s *Store) UserRoleName(username string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok || u.Disabled {
		return ""
	}
	names := []string{}
	for _, id := range u.RoleIDs() {
		if r, ok := s.roles[id]; ok {
			names = append(names, r.Name)
		}
	}
	return strings.Join(names, " · ")
}
