package appdeploy

import (
	"strconv"
	"strings"
)

func groovyString(s string) string { return strings.ReplaceAll(strconv.Quote(s), "$", `\$`) }
func renderGitPipeline(s Spec, t Target, pipeline string) string {
	profile := t.Build
	parameters := `choice(name:'ACTION', choices:['BUILD_AND_DEPLOY','BUILD_IMAGE_ONLY','DEPLOY_EXISTING_IMAGE'], description:'从 Git 构建发布、只构建镜像或部署已有镜像')
    string(name:'GIT_BRANCH', defaultValue:@BRANCH@, description:'代码分支，例如 release、main 或 feature/name')
    `
	parameters = strings.ReplaceAll(parameters, "@BRANCH@", groovyString(s.GitBranch))
	pipeline = strings.Replace(pipeline, "    string(name:'IMAGE_REFERENCE'", "    "+parameters+"string(name:'IMAGE_REFERENCE'", 1)
	pipeline = strings.Replace(pipeline, "description:'关联仓库中的完整镜像标签或摘要'", "description:'仅部署已有镜像时填写；从 Git 构建时自动生成'", 1)
	check := `if(!(params.ACTION in ['BUILD_AND_DEPLOY','BUILD_IMAGE_ONLY','DEPLOY_EXISTING_IMAGE'])) error('作业方式无效')
          if(!(params.GIT_BRANCH ==~ '[A-Za-z0-9][A-Za-z0-9._/-]{0,127}') || params.GIT_BRANCH.contains('..') || params.GIT_BRANCH.contains('//') || params.GIT_BRANCH.endsWith('/') || params.GIT_BRANCH.endsWith('.') || params.GIT_BRANCH.endsWith('.lock')) error('分支名称无效')
          env.SOURCE_BRANCH=params.GIT_BRANCH
          def ref=params.IMAGE_REFERENCE`
	pipeline = strings.Replace(pipeline, "def ref=params.IMAGE_REFERENCE", check, 1)
	pipeline = strings.Replace(pipeline, "if((!tagOK && !digestOK) || ref.endsWith(':latest'))", "if(params.ACTION=='DEPLOY_EXISTING_IMAGE' && ((!tagOK && !digestOK) || ref.endsWith(':latest')))", 1)
	pipeline = strings.Replace(pipeline, "currentBuild.description=", "env.DEPLOY_IMAGE=params.ACTION=='DEPLOY_EXISTING_IMAGE'?ref:'"+profile.Repository+":check-only-"+s.Namespace+"'\n          currentBuild.description=", 1)
	pipeline = strings.ReplaceAll(pipeline, `"$IMAGE_REFERENCE"`, `"$DEPLOY_IMAGE"`)
	pipeline = strings.ReplaceAll(pipeline, `$IMAGE_REFERENCE|$REPLICAS`, `$DEPLOY_IMAGE|$REPLICAS`)
	pipeline = strings.ReplaceAll(pipeline, "!params.CHECK_ONLY }", "!params.CHECK_ONLY && params.ACTION!='BUILD_IMAGE_ONLY' }")
	javaVersion := strings.TrimPrefix(s.BuildTemplate, "maven")
	settings, cache := profile.MavenSettings, profile.MavenCache
	environment := strings.NewReplacer("@URL@", groovyString(s.GitURL), "@CREDENTIAL@", groovyString(profile.GitCredential), "@REPOSITORY@", groovyString(profile.Repository), "@CONTEXT@", groovyString(ContextPath(s)), "@DOCKERFILE@", groovyString(DockerfilePath(s)), "@ARTIFACT@", groovyString(s.ArtifactPath), "@TEMPLATE@", groovyString(s.BuildTemplate), "@SETTINGS@", groovyString(settings), "@CACHE@", groovyString(cache), "@JAVA@", groovyString(javaVersion)).Replace(`
    SOURCE_URL=@URL@
    SOURCE_CREDENTIAL=@CREDENTIAL@
    IMAGE_REPOSITORY=@REPOSITORY@
    BUILD_CONTEXT=@CONTEXT@
    DOCKERFILE_PATH=@DOCKERFILE@
    ARTIFACT_PATH=@ARTIFACT@
    BUILD_TEMPLATE=@TEMPLATE@
    MAVEN_SETTINGS=@SETTINGS@
    MAVEN_CACHE=@CACHE@
    JAVA_VERSION=@JAVA@
`)
	pipeline = strings.Replace(pipeline, "environment { KUBECONFIG=", "environment {"+environment+"    KUBECONFIG=", 1)
	stages := gitCheckoutStage + gitBuildStage + gitPushStage
	stages = strings.ReplaceAll(stages, "@NAMESPACE@", s.Namespace)
	stages = strings.ReplaceAll(stages, "@MAVEN_CACHE_SETUP@", mavenCacheSetup)
	if profile.RegistryCredential != "" {
		login := `withCredentials([usernamePassword(credentialsId:` + groovyString(profile.RegistryCredential) + `, usernameVariable:'REGISTRY_USER', passwordVariable:'REGISTRY_PASS')]) {
          withEnv(['DOCKER_CONFIG='+env.WORKSPACE+'/.docker-auth']) {
            sh '''set +x
              mkdir -p "$DOCKER_CONFIG"
              printf '%s' "$REGISTRY_PASS" | docker login "${IMAGE_REPOSITORY%%/*}" --username "$REGISTRY_USER" --password-stdin >/dev/null
            '''
            @PUSH@
          }
        }`
		stages = strings.Replace(stages, "@PUSH@", strings.Replace(login, "@PUSH@", gitPushSteps, 1), 1)
	} else {
		stages = strings.Replace(stages, "@PUSH@", gitPushSteps, 1)
	}
	pipeline = strings.Replace(pipeline, "    stage('生成配置与服务端预检')", stages+"\n    stage('生成配置与服务端预检')", 1)
	pipeline = strings.Replace(pipeline, "parameters.json' } }", "parameters.json'; dir('app-source') { deleteDir() }; dir('.app-build') { deleteDir() }; dir('.docker-auth') { deleteDir() } } }", 1)
	if s.Nacos != nil && strings.HasPrefix(s.BuildTemplate, "maven") {
		if updated, err := upgradeNacosBuildScript(pipeline); err == nil {
			pipeline = updated
		}
	}
	return renderFrontendPipeline(s, pipeline)
}

const gitCheckoutStage = `    stage('检出 Git 与检查构建配置') {
      when { expression { params.ACTION!='DEPLOY_EXISTING_IMAGE' } }
      steps {
        dir('app-source') {
          deleteDir()
          checkout([$class:'GitSCM', branches:[[name:'*/'+params.GIT_BRANCH]], userRemoteConfigs:[[url:env.SOURCE_URL, credentialsId:env.SOURCE_CREDENTIAL]], extensions:[[$class:'CloneOption', shallow:true, depth:1, noTags:true, timeout:10]]])
          script {
            env.SOURCE_COMMIT=sh(script:'git rev-parse HEAD', returnStdout:true).trim()
            if(!(env.SOURCE_COMMIT ==~ /[a-f0-9]{40}|[a-f0-9]{64}/)) error('无法确定 Git 提交版本')
            env.BUILT_IMAGE=env.IMAGE_REPOSITORY+':b'+env.BUILD_NUMBER+'-@NAMESPACE@-'+currentBuild.startTimeInMillis+'-'+env.SOURCE_COMMIT.take(12)
          }
          sh '''set -eu
            context=$(realpath "$BUILD_CONTEXT")
            root=$(pwd)
            case "$context/" in "$root/"*) ;; *) echo '构建目录超出 Git 仓库'; exit 1;; esac
            test -d "$context"
            if [ "$BUILD_TEMPLATE" = dockerfile ]; then
              file=$(realpath "$BUILD_CONTEXT/$DOCKERFILE_PATH")
              case "$file" in "$context/"*) ;; *) echo 'Dockerfile 超出构建目录'; exit 1;; esac
              test -f "$file" || { echo '仓库中不存在指定的 Dockerfile，请调整路径或选择 Maven 构建'; exit 1; }
            else
              file=$(realpath "$BUILD_CONTEXT/pom.xml")
              case "$file" in "$context/"*) ;; *) echo 'pom.xml 超出构建目录'; exit 1;; esac
              test -f "$file" || { echo '构建目录中不存在 pom.xml'; exit 1; }
              if [ -n "${MAVEN_SETTINGS:-}" ]; then test -r "$MAVEN_SETTINGS"; fi
              @MAVEN_CACHE_SETUP@
            fi
            docker version --format '{{.Server.Version}}'
          '''
        }
      }
    }
`

const gitBuildStage = `    stage('从源码构建镜像') {
      when { expression { !params.CHECK_ONLY && params.ACTION!='DEPLOY_EXISTING_IMAGE' } }
      steps {
        dir('app-source') {
          sh '''set -eu
            context=$(realpath "$BUILD_CONTEXT")
            if [ "$BUILD_TEMPLATE" = dockerfile ]; then
              DOCKER_BUILDKIT=0 docker build -t "$BUILT_IMAGE" -f "$context/$DOCKERFILE_PATH" "$context"
            else
              builder="${K3SOPS_MAVEN_BUILDER_IMAGE:-maven:3.9-eclipse-temurin-$JAVA_VERSION}"
              case "$JAVA_VERSION" in
                8) runtime="${K3SOPS_JAVA8_RUNTIME_IMAGE:-eclipse-temurin:8-jre}" ;;
                17) runtime="${K3SOPS_JAVA17_RUNTIME_IMAGE:-eclipse-temurin:17-jre}" ;;
                21) runtime="${K3SOPS_JAVA21_RUNTIME_IMAGE:-eclipse-temurin:21-jre}" ;;
                *) echo 'Java runtime must be 8, 17 or 21'; exit 1 ;;
              esac
              docker image inspect "$builder" >/dev/null 2>&1 || docker pull "$builder"
              docker image inspect "$runtime" >/dev/null 2>&1 || docker pull "$runtime"
              @MAVEN_CACHE_SETUP@
              mkdir -p "$WORKSPACE/.app-build"
              relative_context="$BUILD_CONTEXT"
              if [ "$relative_context" = . ]; then relative_context=''; fi
              if [ -n "${MAVEN_SETTINGS:-}" ]; then
                docker run --rm --user "$(id -u):$(id -g)" -e MAVEN_CONFIG=/tmp/.m2 -v "$PWD:/workspace" -v "$MAVEN_CACHE:/tmp/maven-repository" -v "$MAVEN_SETTINGS:/tmp/maven-settings.xml:ro" -w "/workspace/$relative_context" "$builder" mvn -B -s /tmp/maven-settings.xml -Dmaven.repo.local=/tmp/maven-repository clean package -DskipTests
              else
                docker run --rm --user "$(id -u):$(id -g)" -e MAVEN_CONFIG=/tmp/.m2 -v "$PWD:/workspace" -v "$MAVEN_CACHE:/tmp/maven-repository" -w "/workspace/$relative_context" "$builder" mvn -B -Dmaven.repo.local=/tmp/maven-repository clean package -DskipTests
              fi
              cd "$context"
              pattern='*/target/*.jar'
              if [ -n "${ARTIFACT_PATH:-}" ]; then pattern="./$ARTIFACT_PATH"; fi
              find . -type f -path "$pattern" ! -name 'original-*.jar' ! -name '*-sources.jar' ! -name '*-javadoc.jar' | sort | while IFS= read -r jar; do
                if unzip -p "$jar" META-INF/MANIFEST.MF 2>/dev/null | grep -qE '^(Main-Class|Start-Class):'; then printf '%s\n' "$jar"; fi
              done > "$WORKSPACE/.app-build/candidates.txt"
              count=$(wc -l < "$WORKSPACE/.app-build/candidates.txt")
              test "$count" -eq 1 || { echo '需要恰好一个可执行 Jar；请在页面指定产物路径，避免部署错误模块'; exit 1; }
              IFS= read -r jar < "$WORKSPACE/.app-build/candidates.txt"
              cp "$jar" "$WORKSPACE/.app-build/application.jar"` + mavenJarCheck + `
              printf 'FROM %s\nWORKDIR /app\nCOPY application.jar /app/application.jar\nENTRYPOINT ["java","-jar","/app/application.jar"]\n' "$runtime" > "$WORKSPACE/.app-build/Dockerfile"
              DOCKER_BUILDKIT=0 docker build -t "$BUILT_IMAGE" "$WORKSPACE/.app-build"
            fi
          '''
        }
      }
    }
`

const gitPushStage = `    stage('推送 Harbor 与记录镜像版本') {
      when { expression { !params.CHECK_ONLY } }
      steps {
        @PUSH@
        script {
          def resolved=readFile('resolved-image.txt').trim()
          if(!resolved.startsWith(env.IMAGE_REPOSITORY+'@sha256:') || !(resolved.substring((env.IMAGE_REPOSITORY+'@').length()) ==~ /sha256:[a-f0-9]{64}/)) error('推送结果缺少可信的镜像摘要')
          env.DEPLOY_IMAGE=resolved
        }
        sh '''` + gitReleaseRecordScript + `'''
        archiveArtifacts artifacts:'k3s-ops-release.json', fingerprint:true
      }
    }
`

// Jenkins may omit empty string parameters from a shell's environment. A manual
// build has no platform release ID; retain supplied IDs and generate a local one
// otherwise. Required inputs still fail explicitly rather than creating a bad record.
const gitReleaseRecordScript = `set -eu
          : "${DEPLOY_IMAGE:?缺少部署镜像摘要}"
          : "${IMAGE_REPOSITORY:?缺少业务镜像仓库}"
          : "${SOURCE_BRANCH:?缺少代码分支}"
          release_id="${RELEASE_ID:-jenkins-${BUILD_NUMBER:-manual}-$(date +%s)}"
          image_tag="${BUILT_IMAGE:-${IMAGE_REFERENCE:-}}"
          test -n "$image_tag" || { echo '缺少镜像版本，无法记录构建结果'; exit 1; }
          printf '{"image":"%s","tag":"%s","commit":"%s","branch":"%s","releaseId":"%s","repository":"%s"}\n' "$DEPLOY_IMAGE" "$image_tag" "${SOURCE_COMMIT:-}" "$SOURCE_BRANCH" "$release_id" "$IMAGE_REPOSITORY" > k3s-ops-release.json
        `

const gitPushSteps = `sh '''set -eu
          if [ "$ACTION" = DEPLOY_EXISTING_IMAGE ]; then
            docker pull "$IMAGE_REFERENCE"
            image="$IMAGE_REFERENCE"
          else
            docker push "$BUILT_IMAGE"
            image="$BUILT_IMAGE"
          fi
          docker image inspect "$image" --format '{{range .RepoDigests}}{{println .}}{{end}}' | awk -F@ -v expected="$IMAGE_REPOSITORY" '$1 == expected {print $0;exit}' > resolved-image.txt
        '''`

// Cache location is controlled by the server. A failed shared cache never requires host-wide chmod.
const mavenCacheSetup = `cache="${MAVEN_CACHE:-$WORKSPACE/.maven-repository}"
              if ! mkdir -p "$cache" 2>/dev/null || ! test -w "$cache"; then
                echo '共享 Maven 缓存目录不可写，使用当前任务工作区缓存'
                cache="$WORKSPACE/.maven-repository"
                mkdir -p "$cache"
              fi
              MAVEN_CACHE=$(cd "$cache" && pwd -P)
              test -w "$MAVEN_CACHE" || { echo 'Maven 缓存目录不可写，请检查 Jenkins 工作区权限'; exit 1; }`
