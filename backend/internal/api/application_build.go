package api

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
)

type applicationBuildProfile struct {
	GitCredential      string   `json:"gitCredential"`
	GitPrefixes        []string `json:"gitPrefixes"`
	RegistryPrefix     string   `json:"registryPrefix"`
	RegistryCredential string   `json:"registryCredential,omitempty"`
	Namespaces         []string `json:"namespaces"`
	MavenSettings      string   `json:"mavenSettings,omitempty"`
	MavenCache         string   `json:"mavenCache,omitempty"`
	ImagePullSecret    string   `json:"imagePullSecret,omitempty"`
}

func applicationBuildProfiles() map[string]applicationBuildProfile {
	profiles := map[string]applicationBuildProfile{}
	if json.Unmarshal([]byte(os.Getenv("K3SOPS_APPBUILD_PROFILES")), &profiles) != nil {
		return map[string]applicationBuildProfile{}
	}
	return profiles
}
func deploymentBuildTarget(spec appdeploy.Spec) (*appdeploy.BuildTarget, error) {
	p, ok := applicationBuildProfiles()[spec.Business]
	allowed := false
	for _, ns := range p.Namespaces {
		allowed = allowed || ns == spec.Namespace
	}
	if !ok || !allowed {
		return nil, fmt.Errorf("此业务与命名空间尚未配置 Git 源码构建连接")
	}
	t := &appdeploy.BuildTarget{GitCredential: p.GitCredential, GitPrefixes: p.GitPrefixes, Repository: strings.TrimRight(p.RegistryPrefix, "/") + "/" + spec.Name, RegistryCredential: p.RegistryCredential, MavenSettings: p.MavenSettings, MavenCache: p.MavenCache, ImagePullSecret: p.ImagePullSecret}
	if err := appdeploy.ValidateBuildTarget(spec, t); err != nil {
		return nil, err
	}
	return t, nil
}
func (s *Server) publicBuildProfiles(user string) []map[string]any {
	profiles := applicationBuildProfiles()
	keys := []string{}
	for k := range profiles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []map[string]any{}
	for _, business := range keys {
		p := profiles[business]
		if !s.userScope(user).AllowsBusiness(business) {
			continue
		}
		namespaces := []string{}
		for _, ns := range p.Namespaces {
			if s.userScope(user).Allows(ns, business) {
				namespaces = append(namespaces, ns)
			}
		}
		if len(namespaces) == 0 {
			continue
		}
		out = append(out, map[string]any{"business": business, "gitPrefixes": p.GitPrefixes, "registryPrefix": p.RegistryPrefix, "namespaces": namespaces, "imagePullSecret": p.ImagePullSecret})
	}
	return out
}
