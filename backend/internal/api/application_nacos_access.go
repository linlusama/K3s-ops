package api

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/nacos"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func applicationNacosPermissions(p applicationNacosProfile, service string) (string, []nacos.Permission, error) {
	if err := p.validateGroupPolicy(); err != nil {
		return "", nil, err
	}
	if p.Namespace == "" || p.Business == "" || p.Tenant == "" || p.Group == "" || strings.ContainsAny(p.Namespace+p.Business+p.Tenant+p.Group+service, ":*?/\\") {
		return "", nil, fmt.Errorf("Nacos 托管业务连接或服务名无效")
	}
	role := "K3SOPS_" + strings.ToUpper(strings.ReplaceAll(p.Namespace, "-", "_")) + "_" + strings.ToUpper(p.Business)
	grants := []nacos.Permission{}
	add := func(resource, action string) {
		for _, g := range grants {
			if g.Resource == resource && g.Action == action {
				return
			}
		}
		grants = append(grants, nacos.Permission{Role: role, Resource: resource, Action: action})
	}
	for _, group := range append(append([]string{}, p.ConfigGroups...), p.Group) {
		if group == "" || strings.ContainsAny(group, ":*?/\\") {
			return "", nil, fmt.Errorf("Nacos 配置分组无效")
		}
		add(p.Tenant+":"+group+":config/*", "r")
	}
	add(p.Tenant+":"+p.discoveryGroup()+":naming/*", "rw")
	add(p.Tenant+":"+p.metadataGroup()+":config/*", "rw")
	if p.DiscoveryGroup != "" {
		// Shared naming and RPC metadata form one trusted technical service domain.
		// Providers also need to publish previously unseen interface mappings. Keep
		// this write permission inside mapping, never a business config group.
		add(p.Tenant+":mapping:config/*", "rw")
		// A named Dubbo registry can intentionally subscribe to an existing
		// provider outside the primary registration group. Sharing the primary group does not move those providers.
		// Permit discovery reads in the server-configured groups of this exact
		// environment/instance/tenant; never grant configuration reads or writes.
		for _, group := range applicationNacosDiscoveryReadGroups(p) {
			if group != p.discoveryGroup() {
				add(p.Tenant+":"+group+":naming/*", "r")
			}
		}
	}
	// Dubbo 3.x probes these fixed keys independently of Spring config imports.
	// Optional properties remain exact read grants, with no global group wildcard.
	add(p.Tenant+":Dubbo-Nacos-Test:config/Dubbo-Nacos-Test", "r")
	add(p.Tenant+":DEFAULT_GROUP:naming/Dubbo-Nacos-Test", "r")
	// Dubbo governance uses a shared technical group; business config groups remain isolated.
	add(p.Tenant+":dubbo:config/*", "r")
	if service != "" {
		add(p.Tenant+":"+service+":config/dubbo.properties", "r")
		add(p.Tenant+":DUBBO_SERVICEDISCOVERY_MIGRATION:config/"+service+".migration", "r")
	}
	return role, grants, nil
}

func applicationNacosDiscoveryReadGroups(p applicationNacosProfile) []string {
	groups := map[string]bool{"DEFAULT_GROUP": true, "COMMON_GROUP": true, p.Group: true, p.discoveryGroup(): true}
	for _, other := range applicationNacosProfiles() {
		if other.Namespace == p.Namespace && other.Instance == p.Instance && other.Tenant == p.Tenant {
			groups[other.Group] = true
			groups[other.discoveryGroup()] = true
		}
	}
	out := make([]string, 0, len(groups))
	for group := range groups {
		if appdeploy.ValidNacosGroup(group) {
			out = append(out, group)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) prepareApplicationNacosAccess(ctx context.Context, p applicationNacosProfile, client *nacos.Instance, service string, configs ...appdeploy.NacosConfigRef) error {
	for _, other := range applicationNacosProfiles() {
		if other.Instance != p.Instance || other.Tenant != p.Tenant || other.Business == p.Business {
			continue
		}
		for _, group := range append(append([]string{}, other.ConfigGroups...), other.Group) {
			own := false
			for _, allowed := range append(append([]string{}, p.ConfigGroups...), p.Group) {
				own = own || allowed == group
			}
			if service != "" && service == group && !own {
				return fmt.Errorf("服务名与其他业务的配置分组冲突")
			}
		}
	}
	role, grants, err := applicationNacosPermissions(p, service)
	if err != nil {
		return err
	}
	// Allow an explicitly selected file without giving the business account
	// access to the rest of the platform configuration group.
	_, hasDevPlatformOwner := devPlatformConfigOwner(applicationNacosProfiles(), p)
	var selectedPlatformConfigs []appdeploy.NacosConfigRef
	if hasDevPlatformOwner && !slices.Contains(p.ConfigGroups, appdeploy.DevPlatformConfigGroup) {
		for _, ref := range configs {
			if ref.Group != appdeploy.DevPlatformConfigGroup {
				continue
			}
			if !appdeploy.ValidNacosGroup(ref.DataID) {
				return fmt.Errorf("Nacos Data ID 无效")
			}
			grants = append(grants, nacos.Permission{Role: role, Resource: p.Tenant + ":" + ref.Group + ":config/" + ref.DataID, Action: "r"})
			selectedPlatformConfigs = append(selectedPlatformConfigs, ref)
		}
	}
	expected := "k3sops_" + strings.ReplaceAll(p.Namespace, "-", "_") + "_" + p.Business
	if client.Username() != expected {
		return fmt.Errorf("Nacos 应用凭据与托管业务账号不匹配，请核对连接")
	}
	secret, err := s.clientset.CoreV1().Secrets(p.Namespace).Get(ctx, p.Secret, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("Nacos 应用凭据不可用")
	}
	if secret.Labels["k3s-ops.io/purpose"] != "nacos-application" || secret.Labels["k3s-ops.io/business"] != p.Business || secret.Annotations["k3s-ops.io/nacos-instance"] != p.Instance || secret.Annotations["k3s-ops.io/nacos-tenant"] != p.Tenant || secret.Annotations["k3s-ops.io/nacos-group"] != p.Group {
		return fmt.Errorf("Nacos 应用凭据的业务归属与连接不一致")
	}
	// Validate the actual Secret credentials before changing grants. Do not create
	// or reset an account when a credential is stale or points at another server.
	if err = client.CheckConfigRead(ctx, p.Tenant, p.Group, "k3sops-connection-preflight"); err != nil {
		// Permission may itself be missing. Login has already succeeded for a 403;
		// a malformed password fails login without an HTTPError from this read.
		if !nacosPermissionDenied(err) {
			return fmt.Errorf("Nacos 应用账号登录或连接失败，请核对当前环境的 Secret 凭据")
		}
	}
	admin, err := s.nacos.Get(p.Instance)
	if err != nil {
		return fmt.Errorf("Nacos 实例不可用")
	}
	changed, err := admin.EnsureRolePermissions(ctx, expected, role, grants)
	if err != nil {
		return fmt.Errorf("Nacos 应用权限预检失败: %w", err)
	}
	if changed && s.audit != nil {
		s.audit.Record(audit.Entry{Actor: "system", Action: "nacos.application.permissions", Target: p.Instance + "/" + role, Namespace: p.Namespace, Summary: "核对业务配置读取、环境服务发现及 RPC 技术元数据权限", Result: "ok"})
	}
	check := func() error {
		refs := [][2]string{{"Dubbo-Nacos-Test", "Dubbo-Nacos-Test"}, {"dubbo", "dubbo.properties"}}
		if service != "" {
			refs = append(refs, [2]string{service, "dubbo.properties"})
		}
		for _, ref := range refs {
			if err := client.CheckConfigRead(ctx, p.Tenant, ref[0], ref[1]); err != nil {
				return err
			}
		}
		for _, ref := range selectedPlatformConfigs {
			if err := client.CheckConfigRead(ctx, p.Tenant, ref.Group, ref.DataID); err != nil {
				return err
			}
		}
		if err := client.CheckConfigRead(ctx, p.Tenant, p.metadataGroup(), "k3sops-connection-preflight"); err != nil {
			return err
		}
		if p.DiscoveryGroup != "" {
			if err := client.CheckNamingRead(ctx, p.Tenant, p.discoveryGroup(), "k3sops-connection-preflight"); err != nil {
				return err
			}
			for _, group := range applicationNacosDiscoveryReadGroups(p) {
				if group != p.discoveryGroup() {
					if err := client.CheckNamingRead(ctx, p.Tenant, group, "k3sops-connection-preflight"); err != nil {
						return err
					}
				}
			}
		}
		return client.CheckNamingRead(ctx, p.Tenant, "DEFAULT_GROUP", "Dubbo-Nacos-Test")
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		err = check()
		if err == nil {
			return nil
		}
		if !changed || !nacosPermissionDenied(err) || time.Now().After(deadline) {
			return fmt.Errorf("Nacos Dubbo 启动探测权限尚不可用，请核对业务连接后重试")
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Nacos 权限预检超时")
		case <-time.After(300 * time.Millisecond):
		}
	}
}
func nacosPermissionDenied(err error) bool {
	h, ok := err.(*nacos.HTTPError)
	return ok && (h.StatusCode == 401 || h.StatusCode == 403)
}

// Startup reconciles fixed compatibility grants for configured business accounts.
// New applications additionally receive their exact optional properties read at
// preview/submit time, so no per-service administrator action is required.
func (s *Server) StartNacosApplicationAccess(ctx context.Context) {
	go func() {
		profiles := applicationNacosProfiles()
		ids := make([]string, 0, len(profiles))
		for id := range profiles {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		ok := 0
		for _, id := range ids {
			if ctx.Err() != nil {
				return
			}
			p := profiles[id]
			check, cancel := context.WithTimeout(ctx, 25*time.Second)
			client, err := s.nacosApplicationClient(check, p)
			if err == nil {
				err = s.prepareApplicationNacosAccess(check, p, client, "")
			}
			cancel()
			if err != nil {
				log.Printf("[nacos] application access %s: %v", id, err)
			} else {
				ok++
			}
		}
		log.Printf("[nacos] application access checked: %d / %d business connections", ok, len(ids))
	}()
}
