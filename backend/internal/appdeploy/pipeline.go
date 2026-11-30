package appdeploy

import (
	"encoding/base64"
	"fmt"
	"strings"
)

func networkPipelineParts(s Spec, network []NetworkResource) (networkSteps, networkValidate, networkApply, networkGuard string) {
	for i, obj := range network {
		file := fmt.Sprintf("network-%d", i)
		networkSteps += fmt.Sprintf("writeFile file:'%s.b64', text:'%s'\n", file, base64.StdEncoding.EncodeToString(obj.JSON))
		networkValidate += fmt.Sprintf("base64 --decode %s.b64 > %s.json\n          kubectl -n '%s' apply --dry-run=server -f %s.json -o name\n", file, file, s.Namespace, file)
		networkGuard += fmt.Sprintf(`
          if kubectl -n '%s' get '%s' '%s' -o json > %s-before.json 2>%s-error.txt; then
            test "$CREATE_ONLY" != true || { echo '同名 %s 已存在，停止新建'; exit 1; }
            marker=$(kubectl -n '%s' get '%s' '%s' -o 'jsonpath={.metadata.labels.k3s-ops\\.io/deployment-id}')
            test "$marker" = '%s' || { echo '访问资源不属于此应用，停止发布'; exit 1; }
          else
            grep -q 'NotFound' %s-error.txt || { cat %s-error.txt >&2; exit 1; }
          fi
`, s.Namespace, obj.Kind, obj.Name, file, file, obj.Kind, s.Namespace, obj.Kind, obj.Name, managedID(s), file, file)
		networkApply += fmt.Sprintf("kubectl -n '%s' \"$verb\" -f %s.json\n", s.Namespace, file)
	}
	return
}

func renderPipeline(s Spec, t Target, workload string, network []NetworkResource) string {
	binding := "'" + t.Kubeconfig + "'"
	if strings.HasPrefix(t.Kubeconfig, "credential:") {
		binding = "credentials('" + strings.TrimPrefix(t.Kubeconfig, "credential:") + "')"
	}
	repo := s.Image
	if FromGit(s) {
		repo = t.Build.Repository
	}
	if i := strings.Index(repo, "@"); i >= 0 {
		repo = repo[:i]
	} else if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	networkSteps, networkValidate, networkApply, networkGuard := networkPipelineParts(s, network)
	pipeline := fmt.Sprintf(`// K3s Ops managed pipeline. Business: %s; environment: %s; namespace: %s.
// Only IMAGE_REFERENCE and REPLICAS vary. Credentials and resource targets are fixed.
pipeline {
  agent any
  options { skipDefaultCheckout(true); disableConcurrentBuilds(); timeout(time:20, unit:'MINUTES'); timestamps(); buildDiscarder(logRotator(numToKeepStr:'100')) }
  parameters {
    string(name:'IMAGE_REFERENCE', defaultValue:'%s', description:'关联仓库中的完整镜像标签或摘要')
    string(name:'REPLICAS', defaultValue:'%d', description:'副本数 1–20')
    string(name:'RELEASE_ID', defaultValue:'', description:'平台任务编号')
    booleanParam(name:'CREATE_ONLY', defaultValue:false, description:'仅新建，遇到同名资源立即停止')
    booleanParam(name:'CHECK_ONLY', defaultValue:false, description:'执行服务端预检，不创建或更新资源')
  }
  environment { KUBECONFIG=%s }
  stages {
    stage('核对参数与目标') {
      steps {
        script {
          def ref=params.IMAGE_REFERENCE
          def prefix='%s'
          def tagOK=ref && ref.startsWith(prefix+':') && (ref.substring(prefix.length()+1) ==~ /[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}/)
          def digestOK=ref && ref.startsWith(prefix+'@') && (ref.substring(prefix.length()+1) ==~ /sha256:[a-f0-9]{64}/)
          if((!tagOK && !digestOK) || ref.endsWith(':latest')) error('镜像必须属于固定仓库，且有明确版本')
          if(!(params.REPLICAS ==~ /[0-9]{1,2}/) || params.REPLICAS.toInteger()<1 || params.REPLICAS.toInteger()>20) error('副本数范围为 1–20')
          if(params.RELEASE_ID && !(params.RELEASE_ID ==~ /[A-Za-z0-9_-]{12,100}/)) error('平台任务编号无效')
          env.RELEASE_ID=params.RELEASE_ID ?: ('jenkins-'+env.BUILD_NUMBER+'-'+currentBuild.startTimeInMillis)
          currentBuild.description='%s/%s · '+env.RELEASE_ID
        }
        writeFile file:'workload.b64', text:'%s'
        %s
        sh '''set -eu
          test "$(kubectl -n '%s' get configmap kube-root-ca.crt -o 'jsonpath={.metadata.uid}')" = '%s' || { echo '命名空间或集群身份不匹配'; exit 1; }
          if kubectl -n '%s' get '%s' '%s' -o json > workload-before.json 2>workload-error.txt; then
            test "$CREATE_ONLY" != true || { echo '同名工作负载已存在，停止新建'; exit 1; }
            marker=$(kubectl -n '%s' get '%s' '%s' -o 'jsonpath={.metadata.labels.k3s-ops\\.io/deployment-id}')
            test "$marker" = '%s' || { echo '工作负载不属于此应用，停止发布'; exit 1; }
          else
            grep -q 'NotFound' workload-error.txt || { cat workload-error.txt >&2; exit 1; }
          fi
          %s
        '''
      }
    }
    stage('生成配置与服务端预检') {
      steps {
        sh '''set -eu
          base64 --decode workload.b64 > workload.base.json
          printf '[{"op":"replace","path":"/spec/template/spec/containers/0/image","value":"%%s"},{"op":"replace","path":"/spec/replicas","value":%%s}]' "$IMAGE_REFERENCE" "$REPLICAS" > parameters.json
          kubectl patch --local=true -f workload.base.json --type=json --patch-file=parameters.json -o json > workload.json
          kubectl -n '%s' apply --dry-run=server -f workload.json -o name
          %s
        '''
      }
    }
    stage('部署应用') {
      when { expression { !params.CHECK_ONLY } }
      steps {
        sh '''set -eu
          verb=apply
          if [ "$CREATE_ONLY" = true ]; then verb=create; fi
          %s
          kubectl -n '%s' "$verb" -f workload.json
        '''
      }
    }
    stage('验证运行状态') {
      when { expression { !params.CHECK_ONLY } }
      steps {
        sh '''set -eu
          kubectl -n '%s' rollout status '%s/%s' --timeout=600s
          actual=$(kubectl -n '%s' get '%s' '%s' -o 'jsonpath={.spec.template.spec.containers[0].image}{"|"}{.spec.replicas}{"|"}{.status.readyReplicas}')
          test "$actual" = "$IMAGE_REFERENCE|$REPLICAS|$REPLICAS" || { echo '镜像或就绪副本与计划不一致'; exit 1; }
        '''
      }
    }
  }
  post { always { sh 'rm -f workload.b64 workload.base.json workload.json workload-before.json workload-error.txt network-*.b64 network-*.json network-*-error.txt parameters.json' } }
}
`, s.Business, s.Environment, s.Namespace, s.Image, s.Replicas, binding, repo, s.Namespace, s.Name, workload, networkSteps, s.Namespace, t.NamespaceCAUID, s.Namespace, s.Kind, s.Name, s.Namespace, s.Kind, s.Name, managedID(s), networkGuard, s.Namespace, networkValidate, networkApply, s.Namespace, s.Namespace, s.Kind, s.Name, s.Namespace, s.Kind, s.Name)
	if FromGit(s) {
		pipeline = renderGitPipeline(s, t, pipeline)
	}
	if guarded, err := addAutomationGate(pipeline); err == nil {
		pipeline = guarded
	}
	if persistent, err := configureManagedWorkloadApply(pipeline, s); err == nil {
		pipeline = persistent
	}
	return pipeline
}
