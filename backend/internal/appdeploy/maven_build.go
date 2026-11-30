package appdeploy

import (
	"fmt"
	"strings"
)

// Check the packaged classes, not source names: a successful Maven build may
// still write an obsolete template package into Spring Boot's Start-Class.
const mavenJarCheck = `
              # K3SOPS_JAR_ENTRYPOINT_CHECK: reject broken packages before image push or deployment.
              unzip -Z1 "$WORKSPACE/.app-build/application.jar" > "$WORKSPACE/.app-build/jar-entries.txt"
              unzip -p "$WORKSPACE/.app-build/application.jar" META-INF/MANIFEST.MF > "$WORKSPACE/.app-build/jar-manifest.txt"
              manifest_attribute() {
                awk -v key="$1" '
                  function emit() { if (tolower(substr(line,1,length(key)+2)) == tolower(key ": ")) print substr(line,length(key)+3) }
                  { sub(sprintf("%c$",13), "") }
                  /^$/ { emit(); line=""; exit }
                  /^ / { line=line substr($0,2); next }
                  { emit(); line=$0 }
                  END { emit() }
                ' "$WORKSPACE/.app-build/jar-manifest.txt"
              }
              check_class() {
                class_name="$1"
                class_prefix="$2"
                printf '%s' "$class_name" | LC_ALL=C awk 'NR != 1 || $0 !~ /^[A-Za-z_$][A-Za-z0-9_$]*([.][A-Za-z_$][A-Za-z0-9_$]*)*$/ { bad=1 } END { exit bad || NR != 1 }' || {
                  echo '可执行 Jar 的启动类配置缺失或无效；请检查 Maven 打包配置。尚未推送镜像或部署。'; exit 1;
                }
                class_file="$class_prefix$(printf '%s' "$class_name" | tr . /).class"
                grep -qxF "$class_file" "$WORKSPACE/.app-build/jar-entries.txt" || {
                  echo "可执行 Jar 缺少启动类 ${class_name}；请修正 spring-boot-maven-plugin 的 mainClass 或选择正确产物。尚未推送镜像或部署。"; exit 1;
                }
              }
              main_class=$(manifest_attribute Main-Class)
              check_class "$main_class" ''
              start_class=$(manifest_attribute Start-Class)
              case "$main_class" in
                org.springframework.boot.loader.*) check_class "$start_class" 'BOOT-INF/classes/' ;;
                *) if [ -n "$start_class" ]; then check_class "$start_class" ''; fi ;;
              esac
              echo "已验证 Jar 启动类：${start_class:-$main_class}"
`

func upgradeMavenBuildScript(script string) (string, error) {
	if strings.Contains(script, "K3SOPS_JAR_ENTRYPOINT_CHECK") {
		return script, nil
	}
	const marker = `cp "$jar" "$WORKSPACE/.app-build/application.jar"`
	if strings.Count(script, marker) != 1 {
		return "", fmt.Errorf("无法定位唯一 Maven 产物检查位置")
	}
	return strings.Replace(script, marker, marker+mavenJarCheck, 1), nil
}

// Refresh older managed Maven jobs too. Custom Dockerfiles retain their own
// build process; image-only jobs do not produce a Maven artifact to inspect.
func UpgradeManagedMavenBuild(raw string, s Spec) (string, error) {
	// This refresh changes build checks only. Keep resource ownership checks,
	// without requiring the network editor's single-port representation.
	if _, err := ReadManagedNetwork(raw, s); err != nil {
		return "", err
	}
	script, err := PipelineScript(raw)
	if err != nil {
		return "", err
	}
	if !strings.Contains(script, "    SOURCE_URL=") {
		return raw, nil
	}
	template, err := literalValue(script, "BUILD_TEMPLATE")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(template, "maven") {
		return raw, nil
	}
	next, err := upgradeMavenBuildScript(script)
	if err != nil {
		return "", err
	}
	if s.Nacos != nil {
		next, err = upgradeNacosBuildScript(next)
		if err != nil {
			return "", err
		}
	}
	if next == script {
		return raw, nil
	}
	return replacePipelineScript(raw, next)
}
