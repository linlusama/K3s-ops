package appdeploy

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

const ApplicationTypeLabel = "k3s-ops.io/application-type"

//go:embed frontend_asset_validator.py
var frontendAssetValidator string

type FrontendBuild struct {
	NodeVersion    string `json:"nodeVersion"`
	PackageManager string `json:"packageManager"`
	InstallCommand string `json:"installCommand"`
	BuildCommand   string `json:"buildCommand"`
	OutputDir      string `json:"outputDir"`
	NginxConfig    string `json:"nginxConfig"`
}

func ApplicationType(s Spec) string {
	if s.ApplicationType != "" {
		return s.ApplicationType
	}
	if s.BuildTemplate == "node" {
		return "frontend"
	}
	if strings.HasPrefix(s.BuildTemplate, "maven") {
		return "backend"
	}
	name := strings.ToLower(s.Name)
	if strings.Contains(name, "-fe") || strings.Contains(name, "frontend") || strings.HasSuffix(name, "-h5") || strings.HasSuffix(name, "-web") {
		return "frontend"
	}
	return "backend"
}

func defaultFrontend() FrontendBuild {
	return FrontendBuild{NodeVersion: "22", PackageManager: "npm", BuildCommand: "npm run build", OutputDir: "dist"}
}

func frontendSettings(s Spec) FrontendBuild {
	if s.Frontend != nil {
		return *s.Frontend
	}
	return defaultFrontend()
}

func validBuildCommand(command string) bool {
	if len(command) > 4000 {
		return false
	}
	for _, c := range command {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return false
		}
	}
	return true
}

func validateApplicationType(s Spec) error {
	if s.ApplicationType != "" && s.ApplicationType != "frontend" && s.ApplicationType != "backend" {
		return fmt.Errorf("请选择前端应用或后端服务")
	}
	if ApplicationType(s) == "frontend" {
		if strings.HasPrefix(s.BuildTemplate, "maven") {
			return fmt.Errorf("前端应用请选择 Node 静态站点或仓库 Dockerfile 构建")
		}
		if s.Nacos != nil {
			return fmt.Errorf("前端应用不使用 Spring Nacos 接入，请在后端服务中配置")
		}
	} else if s.BuildTemplate == "node" || s.Frontend != nil {
		return fmt.Errorf("Node 前端构建配置只适用于前端应用")
	}
	if !FromGit(s) || (s.BuildTemplate != "node" && s.Frontend == nil) {
		return nil
	}
	if s.Frontend == nil {
		return fmt.Errorf("请填写前端的 Node 版本、构建命令与产物目录")
	}
	f := *s.Frontend
	if _, err := NormalizeNodeVersion(f.NodeVersion); err != nil {
		return err
	}
	switch f.PackageManager {
	case "npm", "yarn", "pnpm":
	default:
		return fmt.Errorf("请选择 npm、Yarn 或 pnpm")
	}
	if strings.TrimSpace(f.BuildCommand) == "" || !validBuildCommand(f.BuildCommand) || !validBuildCommand(f.InstallCommand) {
		return fmt.Errorf("请填写前端构建命令，命令最多 4000 字符且不能包含控制字符")
	}
	if !relativeBuildPath(f.OutputDir, false) || f.OutputDir == "." {
		return fmt.Errorf("前端产物目录应为 dist、build 或 dist/build/h5 等相对目录，不能使用仓库根目录或 ..")
	}
	if f.NginxConfig != "" && (!relativeBuildPath(f.NginxConfig, false) || f.NginxConfig == ".") {
		return fmt.Errorf("Nginx 配置必须是构建目录内的相对文件路径")
	}
	if s.BuildTemplate == "node" && s.Port < 1 {
		return fmt.Errorf("前端静态站点需要配置 Nginx 容器端口")
	}
	return nil
}

func frontendEnvironment(s Spec) map[string]string {
	f := frontendSettings(s)
	return map[string]string{
		"FRONTEND_NODE_VERSION":    f.NodeVersion,
		"FRONTEND_PACKAGE_MANAGER": f.PackageManager,
		"FRONTEND_OUTPUT_DIR":      f.OutputDir,
		"FRONTEND_NGINX_CONFIG":    f.NginxConfig,
		"FRONTEND_PORT":            strconv.Itoa(int(s.Port)),
	}
}

func renderFrontendPipeline(s Spec, pipeline string) string {
	if ApplicationType(s) != "frontend" {
		return pipeline
	}
	f := frontendSettings(s)
	parameters := "    string(name:'FRONTEND_BUILD_COMMAND', defaultValue:" + groovyString(f.BuildCommand) + ", description:'前端编译命令，在 Node 构建容器的源码目录执行')\n" +
		"    string(name:'FRONTEND_INSTALL_COMMAND', defaultValue:" + groovyString(f.InstallCommand) + ", description:'选填；留空按包管理器与锁文件安装依赖')\n"
	pipeline = strings.Replace(pipeline, "    string(name:'IMAGE_REFERENCE'", parameters+"    string(name:'IMAGE_REFERENCE'", 1)
	var environment strings.Builder
	for _, key := range []string{"FRONTEND_NODE_VERSION", "FRONTEND_PACKAGE_MANAGER", "FRONTEND_OUTPUT_DIR", "FRONTEND_NGINX_CONFIG", "FRONTEND_PORT"} {
		environment.WriteString("    " + key + "=" + groovyString(frontendEnvironment(s)[key]) + "\n")
	}
	pipeline = strings.Replace(pipeline, "    SOURCE_URL=", environment.String()+"    SOURCE_URL=", 1)
	guard := `if(params.ACTION!='DEPLOY_EXISTING_IMAGE' && env.BUILD_TEMPLATE=='node') {
            def buildCommand=params.FRONTEND_BUILD_COMMAND ?: ''
            def installCommand=params.FRONTEND_INSTALL_COMMAND ?: ''
            if(!buildCommand.trim() || buildCommand.length()>4000 || installCommand.length()>4000 || buildCommand.indexOf(0)>=0 || installCommand.indexOf(0)>=0) error('前端构建命令为空或过长')
            env.FRONTEND_BUILD_COMMAND=buildCommand
            env.FRONTEND_INSTALL_COMMAND=installCommand
          }
          env.SOURCE_BRANCH=params.GIT_BRANCH`
	pipeline = strings.Replace(pipeline, "env.SOURCE_BRANCH=params.GIT_BRANCH", guard, 1)
	// Both branches remain in frontend pipelines so saved settings can switch
	// between a static build and a repository-owned SSR/custom Dockerfile.
	pipeline = strings.Replace(pipeline, "            else\n              file=$(realpath", "            elif [ \"$BUILD_TEMPLATE\" = node ]; then\n              test -f \"$context/package.json\" || { echo '前端构建目录中不存在 package.json'; exit 1; }\n            else\n              file=$(realpath", 1)
	pipeline = strings.Replace(pipeline, "            else\n              builder=", "            elif [ \"$BUILD_TEMPLATE\" = node ]; then\n"+strings.ReplaceAll(frontendBuildShell, `\`, `\\`)+"\n            else\n              builder=", 1)
	pipeline = addFrontendAssetValidation(s, pipeline)
	if updated, err := UpgradeFrontendNodeScript(pipeline, f.NodeVersion); err == nil {
		pipeline = updated
	}
	return pipeline
}

func addFrontendAssetValidation(s Spec, pipeline string) string {
	if !s.Service || s.Exposure != "nodeport" && s.Exposure != "ingress" {
		return pipeline
	}
	command := ""
	if s.Exposure == "nodeport" {
		command = fmt.Sprintf(`          port=$(kubectl -n '%s' get service '%s' -o 'jsonpath={.spec.ports[0].nodePort}')
          test -n "$port" || { echo '前端 NodePort 尚未建立'; exit 1; }
          api=$(kubectl config view --minify -o 'jsonpath={.clusters[0].cluster.server}')
          python frontend-assets.py --node-port "$port" "$api"`, s.Namespace, s.Name)
	} else {
		scheme := "http"
		if s.TLSSecret != "" {
			scheme = "https"
		}
		url := scheme + "://" + s.IngressHost + s.IngressPath
		command = "          python frontend-assets.py '" + strings.ReplaceAll(url, "'", `'"'"'`) + "'"
	}
	stage := fmt.Sprintf(`    stage('验证前端资源') {
      when { expression { !params.CHECK_ONLY && params.ACTION!='BUILD_IMAGE_ONLY' } }
      steps {
        writeFile file:'frontend-assets.b64', text:'%s'
        sh '''set -eu
          base64 --decode frontend-assets.b64 > frontend-assets.py
%s
        '''
      }
    }
`, base64.StdEncoding.EncodeToString([]byte(frontendAssetValidator)), command)
	return strings.Replace(pipeline, "\n  }\n  post {", "\n"+stage+"  }\n  post {", 1)
}

// User commands are passed as container environment values, never interpolated
// into Groovy or the Jenkins host's shell. Only the source checkout is mounted.
const frontendBuildShell = `              : "${FRONTEND_BUILD_COMMAND:?请填写 FRONTEND_BUILD_COMMAND}"
              builder="node:$FRONTEND_NODE_VERSION-bookworm-slim"
              if [ "$FRONTEND_NODE_VERSION" = 14 ]; then
                builder='node:14.21.3-alpine'
              elif [ "$FRONTEND_NODE_VERSION" = 16 ] || [ "$FRONTEND_NODE_VERSION" = 18 ]; then
                builder="node:$FRONTEND_NODE_VERSION-bullseye-slim"
              fi
              builder="${K3SOPS_NODE_BUILDER_IMAGE:-$builder}"
              runtime="${K3SOPS_NGINX_RUNTIME_IMAGE:-nginx:1.28-alpine}"
              docker image inspect "$builder" >/dev/null 2>&1 || docker pull "$builder"
              docker image inspect "$runtime" >/dev/null 2>&1 || docker pull "$runtime"
              export FRONTEND_INSTALL_COMMAND="${FRONTEND_INSTALL_COMMAND:-}"
              docker run --rm --init --cpus=2 --memory=3500m --pids-limit=512 --cap-drop=ALL --security-opt=no-new-privileges \
                --user "$(id -u):$(id -g)" -e HOME=/tmp -e CI=true -e NODE_OPTIONS=--max_old_space_size=2800 \
                -e COREPACK_HOME=/tmp/corepack -e FRONTEND_PACKAGE_MANAGER -e FRONTEND_OUTPUT_DIR \
                -e FRONTEND_BUILD_COMMAND -e FRONTEND_INSTALL_COMMAND \
                -v "$PWD:/workspace" -w "/workspace/$BUILD_CONTEXT" "$builder" sh -eu -c '
                  rm -rf -- "$FRONTEND_OUTPUT_DIR"
                  if [ -n "$FRONTEND_INSTALL_COMMAND" ]; then
                    sh -eu -c "$FRONTEND_INSTALL_COMMAND"
                  else
                    case "$FRONTEND_PACKAGE_MANAGER" in
                      npm) if [ -f package-lock.json ]; then npm ci --no-audit --no-fund; else npm install --no-audit --no-fund; fi ;;
                      yarn) corepack yarn install --frozen-lockfile ;;
                      pnpm) corepack pnpm install --frozen-lockfile ;;
                      *) echo "无效的前端包管理器"; exit 1 ;;
                    esac
                  fi
                  sh -eu -c "$FRONTEND_BUILD_COMMAND"
                '
              output=$(realpath "$context/$FRONTEND_OUTPUT_DIR")
              case "$output/" in "$context/"?*) ;; *) echo '前端产物目录超出源码目录'; exit 1;; esac
              test -s "$output/index.html" || { echo '前端产物中缺少 index.html，请核对构建命令和产物目录；SSR 项目使用仓库 Dockerfile'; exit 1; }
              find "$output" -type l | while IFS= read -r link; do
                resolved=$(realpath "$link")
                case "$resolved/" in "$output/"*) ;; *) echo '前端产物包含指向目录外的链接'; exit 1;; esac
              done
              rm -rf "$WORKSPACE/.app-build"
              mkdir -p "$WORKSPACE/.app-build/html"
              cp -LR "$output/." "$WORKSPACE/.app-build/html/"
              if [ -n "${FRONTEND_NGINX_CONFIG:-}" ]; then
                config=$(realpath "$context/$FRONTEND_NGINX_CONFIG")
                case "$config/" in "$context/"*) ;; *) echo 'Nginx 配置超出源码目录'; exit 1;; esac
                test -f "$config"
                cp "$config" "$WORKSPACE/.app-build/default.conf"
              else
                printf '%s\n' "server {" "  listen $FRONTEND_PORT;" '  server_name _;' '  root /usr/share/nginx/html;' '  index index.html;' '  location / { try_files $uri $uri/ /index.html; }' '  location ~* \.(js|css|png|jpg|jpeg|gif|svg|ico|woff2?)$ { try_files $uri =404; }' '}' > "$WORKSPACE/.app-build/default.conf"
              fi
              printf 'FROM %s\nRUN rm -rf /usr/share/nginx/html/*\nCOPY html/ /usr/share/nginx/html/\nCOPY default.conf /etc/nginx/conf.d/default.conf\nRUN find /usr/share/nginx/html -type d -exec chmod 755 {} + && find /usr/share/nginx/html -type f -exec chmod 644 {} +\nRUN nginx -t\nEXPOSE %s\nENTRYPOINT ["nginx"]\nCMD ["-g","daemon off;"]\n' "$runtime" "$FRONTEND_PORT" > "$WORKSPACE/.app-build/Dockerfile"
              DOCKER_BUILDKIT=0 docker build -t "$BUILT_IMAGE" "$WORKSPACE/.app-build"`
