package appdeploy

import (
	"fmt"
	"strings"
)

const nacosMavenArguments = " -Dnacos.version=2.5.3 -Dnacos.client.version=2.5.3 -Dnacos-client.version=2.5.3"
const nacosSDKCheck = `
              # K3SOPS_NACOS_SDK_CHECK: scoped auth requires the 2.x client protocol.
              unzip -Z1 "$WORKSPACE/.app-build/application.jar" > "$WORKSPACE/.app-build/jar-entries.txt"
              if grep -qE '^BOOT-INF/lib/nacos-client-1[.]' "$WORKSPACE/.app-build/jar-entries.txt"; then
                echo 'Nacos 客户端仍为 1.x，不支持当前环境的分组授权和配置订阅；请在项目 dependencyManagement 中升级 nacos-client 到 2.5.3。尚未推送镜像或部署。'
                exit 1
              fi
              if ! grep -qE '^BOOT-INF/lib/nacos-client-2[.]' "$WORKSPACE/.app-build/jar-entries.txt"; then
                echo 'Nacos 接入要求可验证的 2.x 客户端，请核对 Maven 可执行 Jar 的依赖。尚未推送镜像或部署。'
                exit 1
              fi
`

func upgradeNacosBuildScript(script string) (string, error) {
	const maven = "clean package -DskipTests"
	if !strings.Contains(script, maven) {
		return "", fmt.Errorf("托管 Maven 构建语句已变化，无法自动核对 Nacos 客户端")
	}
	// Normalize before replacement, making upgrades independent of repeated calls.
	script = strings.ReplaceAll(script, maven+nacosMavenArguments, maven)
	script = strings.ReplaceAll(script, maven, maven+nacosMavenArguments)
	if !strings.Contains(script, "K3SOPS_NACOS_SDK_CHECK") {
		const marker = `cp "$jar" "$WORKSPACE/.app-build/application.jar"`
		if strings.Count(script, marker) != 1 {
			return "", fmt.Errorf("无法定位唯一 Maven 产物检查位置")
		}
		script = strings.Replace(script, marker, marker+nacosSDKCheck, 1)
	}
	return script, nil
}

// UpgradeManagedNacosBuild applies the same SDK baseline to older managed jobs.
// Dockerfile builds keep their project-defined dependency installation.
func UpgradeManagedNacosBuild(raw string, s Spec) (string, error) {
	if s.Nacos == nil {
		return raw, nil
	}
	settings, err := ReadPublishSettings(raw, s)
	if err != nil {
		return "", err
	}
	if settings.Source != "git" || !strings.HasPrefix(settings.BuildTemplate, "maven") {
		return raw, nil
	}
	script, err := PipelineScript(raw)
	if err != nil {
		return "", err
	}
	next, err := upgradeNacosBuildScript(script)
	if err != nil {
		return "", err
	}
	if next == script {
		return raw, nil
	}
	return replacePipelineScript(raw, next)
}
