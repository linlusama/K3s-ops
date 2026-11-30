package api

import (
	"fmt"
	"slices"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
)

// Dev platform files may be selected through another business connection by
// operators who already have access to the owning business.
func devPlatformConfigOwner(profiles map[string]applicationNacosProfile, selected applicationNacosProfile) (applicationNacosProfile, bool) {
	owner, ok := profiles["dev-platform"]
	return owner, ok && selected.Namespace == "dev" && selected.Tenant == "dev" &&
		owner.Business == "platform" && owner.Namespace == selected.Namespace && owner.Tenant == selected.Tenant &&
		owner.Instance == selected.Instance && owner.Group == appdeploy.DevPlatformConfigGroup &&
		slices.Contains(owner.ConfigGroups, appdeploy.DevPlatformConfigGroup) && owner.validateGroupPolicy() == nil
}

func applicationNacosDefaultGroup(profiles map[string]applicationNacosProfile, profile applicationNacosProfile, platformAllowed bool) string {
	if _, ok := devPlatformConfigOwner(profiles, profile); ok &&
		(platformAllowed || slices.Contains(profile.ConfigGroups, appdeploy.DevPlatformConfigGroup)) {
		return appdeploy.DevPlatformConfigGroup
	}
	return profile.Group
}

func (s *Server) authorizeDevPlatformConfigs(c *gin.Context, spec appdeploy.Spec, previous *appdeploy.NacosBinding) error {
	if spec.Namespace != "dev" || spec.Nacos == nil {
		return nil
	}
	profile := applicationNacosProfiles()[spec.Nacos.Profile]
	if slices.Contains(profile.ConfigGroups, appdeploy.DevPlatformConfigGroup) ||
		s.accessScope(c).AllowsApplication("dev", "platform", "backend") {
		return nil
	}
	for _, ref := range spec.Nacos.Configs {
		if ref.Group == appdeploy.DevPlatformConfigGroup && (previous == nil ||
			previous.Profile != spec.Nacos.Profile || !slices.Contains(previous.Configs, ref)) {
			return fmt.Errorf("引用 dev 的 PLATFORM_GROUP 配置需要平台业务的授权")
		}
	}
	return nil
}
