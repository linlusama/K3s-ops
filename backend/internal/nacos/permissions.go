package nacos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Permission is a Nacos grant. Application policy is chosen by the API from
// trusted server profiles; caller-supplied resource patterns are never accepted.
type Permission struct {
	Role     string `json:"role"`
	Resource string `json:"resource"`
	Action   string `json:"action"`
}

func (i *Instance) Username() string { return i.user }

// CheckConfigRead treats a missing optional key as an authorized read. A 403 is
// never confused with a missing key: this distinction is needed by Dubbo probes.
func (i *Instance) CheckConfigRead(ctx context.Context, tenant, group, dataID string) error {
	_, err := i.getContext(ctx, "/v1/cs/configs", url.Values{"tenant": {tenant}, "group": {group}, "dataId": {dataID}})
	var h *HTTPError
	if errors.As(err, &h) && h.StatusCode == http.StatusNotFound {
		return nil
	}
	return err
}

func (i *Instance) CheckNamingRead(ctx context.Context, tenant, group, service string) error {
	_, err := i.getContext(ctx, "/v1/ns/instance/list", url.Values{"namespaceId": {tenant}, "groupName": {group}, "serviceName": {service}, "healthyOnly": {"false"}})
	var h *HTTPError
	if errors.As(err, &h) && h.StatusCode == http.StatusNotFound {
		return nil
	}
	return err
}

// EnsureRolePermissions only appends missing grants after checking the role is
// actually assigned to the expected account. It does not create users, attach
// roles, change passwords, remove grants, or broaden a caller's requested action.
func (i *Instance) EnsureRolePermissions(ctx context.Context, username, role string, wanted []Permission) (bool, error) {
	for _, p := range wanted {
		if p.Role != role || p.Resource == "" || (p.Action != "r" && p.Action != "rw") {
			return false, fmt.Errorf("Nacos 应用权限策略无效")
		}
	}
	body, err := i.getContext(ctx, "/v1/auth/roles", url.Values{"username": {username}, "search": {"accurate"}, "pageNo": {"1"}, "pageSize": {"200"}})
	if err != nil {
		return false, fmt.Errorf("无法核对 Nacos 应用角色: %w", err)
	}
	var bindings struct {
		Items []struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"pageItems"`
	}
	if json.Unmarshal(body, &bindings) != nil {
		return false, fmt.Errorf("Nacos 角色响应无效")
	}
	bound := false
	for _, b := range bindings.Items {
		if b.Username == username && b.Role == role {
			bound = true
		}
	}
	if !bound {
		return false, fmt.Errorf("Nacos 应用账号与托管业务角色不匹配")
	}
	current, err := i.rolePermissions(ctx, role)
	if err != nil {
		return false, err
	}
	changed := false
	for _, p := range wanted {
		if p.Role != role || p.Resource == "" || (p.Action != "r" && p.Action != "rw") {
			return changed, fmt.Errorf("Nacos 应用权限策略无效")
		}
		if hasPermission(current, p) {
			continue
		}
		if err = i.addPermission(ctx, p); err != nil {
			// A parallel plan may have inserted the same grant. Recover that race only
			// when the exact desired permission can be read back from the server.
			now, readErr := i.rolePermissions(ctx, role)
			if readErr != nil || !hasPermission(now, p) {
				return changed, err
			}
		} else {
			changed = true
		}
		current = append(current, p)
	}
	return changed, nil
}
func hasPermission(all []Permission, p Permission) bool {
	for _, g := range all {
		if g.Role == p.Role && g.Resource == p.Resource && (g.Action == p.Action || (p.Action == "r" && g.Action == "rw")) {
			return true
		}
	}
	return false
}
func (i *Instance) rolePermissions(ctx context.Context, role string) ([]Permission, error) {
	all := []Permission{}
	for page := 1; page <= 100; page++ {
		body, err := i.getContext(ctx, "/v1/auth/permissions", url.Values{"role": {role}, "search": {"accurate"}, "pageNo": {fmt.Sprint(page)}, "pageSize": {"200"}})
		if err != nil {
			return nil, fmt.Errorf("无法核对 Nacos 业务权限: %w", err)
		}
		var result struct {
			Total int          `json:"totalCount"`
			Items []Permission `json:"pageItems"`
		}
		if json.Unmarshal(body, &result) != nil {
			return nil, fmt.Errorf("Nacos 权限响应无效")
		}
		for _, p := range result.Items {
			if p.Role == role {
				all = append(all, p)
			}
		}
		if len(result.Items) < 200 || page*200 >= result.Total {
			return all, nil
		}
	}
	return nil, fmt.Errorf("Nacos 业务权限数量超出预检范围")
}
func (i *Instance) addPermission(ctx context.Context, p Permission) error {
	token, err := i.login()
	if err != nil {
		return err
	}
	form := url.Values{"role": {p.Role}, "resource": {p.Resource}, "action": {p.Action}, "accessToken": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, i.BaseURL+"/v1/auth/permissions", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("Nacos 应用权限写入失败")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return fmt.Errorf("Nacos 应用权限写入 HTTP %d", resp.StatusCode)
	}
	var result struct {
		Code int `json:"code"`
	}
	if string(body) != "true" && (json.Unmarshal(body, &result) != nil || result.Code != 200) {
		return fmt.Errorf("Nacos 未确认应用权限写入")
	}
	return nil
}
