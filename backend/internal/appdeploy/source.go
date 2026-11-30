package appdeploy

import (
	"fmt"
	"k8s.io/apimachinery/pkg/util/validation"
	"net/url"
	"regexp"
	"strings"
)

// All credentials and destinations come from trusted server configuration, never form fields.
type BuildTarget struct {
	GitCredential      string   `json:"gitCredential"`
	GitPrefixes        []string `json:"gitPrefixes"`
	Repository         string   `json:"repository"`
	RegistryCredential string   `json:"registryCredential,omitempty"`
	MavenSettings      string   `json:"mavenSettings,omitempty"`
	MavenCache         string   `json:"mavenCache,omitempty"`
	ImagePullSecret    string   `json:"imagePullSecret,omitempty"`
}

func FromGit(s Spec) bool { return s.Source == "git" }
func ContextPath(s Spec) string {
	if s.BuildContext != "" {
		return s.BuildContext
	}
	return "."
}
func DockerfilePath(s Spec) string {
	if s.Dockerfile != "" {
		return s.Dockerfile
	}
	return "Dockerfile"
}
func ValidBranch(v string) bool {
	return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`).MatchString(v) && !strings.Contains(v, "..") && !strings.Contains(v, "//") && !strings.HasSuffix(v, "/") && !strings.HasSuffix(v, ".") && !strings.HasSuffix(v, ".lock")
}
func relativeBuildPath(v string, glob bool) bool {
	if v == "." {
		return !glob
	}
	if v == "" || len(v) > 200 || strings.HasPrefix(v, "/") {
		return false
	}
	pattern := `^[A-Za-z0-9_./-]+$`
	if glob {
		pattern = `^[A-Za-z0-9_.*?/-]+$`
	}
	if !regexp.MustCompile(pattern).MatchString(v) {
		return false
	}
	for _, part := range strings.Split(v, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func validateSource(s Spec) error {
	if err := validateApplicationType(s); err != nil {
		return err
	}
	switch s.Source {
	case "", "image":
		return nil
	case "git":
	default:
		return fmt.Errorf("请选择 Git 源码构建或使用已有镜像")
	}
	if s.Image != "" {
		return fmt.Errorf("Git 构建会自动生成镜像，不需要填写已有镜像")
	}
	u, err := url.Parse(s.GitURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || strings.ContainsAny(s.GitURL, "\r\n\t '") || !relativeBuildPath(strings.TrimPrefix(u.Path, "/"), false) || strings.Count(strings.Trim(u.Path, "/"), "/") < 1 {
		return fmt.Errorf("请填写 HTTP/HTTPS Git 仓库地址，认证由 Jenkins 凭据提供，不在地址中填写密码或令牌")
	}
	if !ValidBranch(s.GitBranch) {
		return fmt.Errorf("Git 分支名称无效，请填写 release、main 或 feature/name 等分支名")
	}
	switch s.BuildTemplate {
	case "dockerfile", "maven8", "maven17", "maven21", "node":
	default:
		return fmt.Errorf("请选择与应用类型匹配的 Node、Dockerfile 或 Maven 构建方式")
	}
	if !relativeBuildPath(ContextPath(s), false) {
		return fmt.Errorf("构建目录必须是仓库内的相对路径，不能使用 ..")
	}
	if s.BuildTemplate == "dockerfile" && !relativeBuildPath(DockerfilePath(s), false) {
		return fmt.Errorf("Dockerfile 必须是构建目录内的相对文件路径")
	}
	if s.ArtifactPath != "" && !relativeBuildPath(s.ArtifactPath, true) {
		return fmt.Errorf("Jar 产物路径必须位于构建目录内，可使用 target/*.jar 等模式")
	}
	return nil
}
func ValidateBuildTarget(s Spec, t *BuildTarget) error {
	if t == nil {
		return fmt.Errorf("此业务尚未接入 Git 构建与 Harbor，请先配置业务构建连接")
	}
	if t.ImagePullSecret != "" && len(validation.IsDNS1123Subdomain(t.ImagePullSecret)) > 0 {
		return fmt.Errorf("业务镜像拉取凭据名称无效")
	}
	identifier := regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	if !identifier.MatchString(t.GitCredential) || t.RegistryCredential != "" && !identifier.MatchString(t.RegistryCredential) {
		return fmt.Errorf("Jenkins 构建凭据配置无效")
	}
	if ValidateImage(t.Repository+":check") != nil || strings.Contains(t.Repository, "@") || !strings.Contains(t.Repository, "/") {
		return fmt.Errorf("构建镜像仓库配置无效")
	}
	allowed := false
	for _, prefix := range t.GitPrefixes {
		u, e := url.Parse(prefix)
		if e == nil && u.User == nil && strings.HasSuffix(prefix, "/") && strings.HasPrefix(s.GitURL, prefix) {
			allowed = true
		}
	}
	if !allowed {
		return fmt.Errorf("Git 仓库不在此业务允许的代码目录内，请检查所属业务与仓库地址")
	}
	for _, v := range []string{t.MavenSettings, t.MavenCache} {
		if v != "" && (!strings.HasPrefix(v, "/") || !regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`).MatchString(v) || strings.Contains(v, "..")) {
			return fmt.Errorf("Maven 构建配置路径无效")
		}
	}
	return nil
}
