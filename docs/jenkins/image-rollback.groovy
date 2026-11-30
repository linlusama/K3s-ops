// Install with scripts/provision-image-rollback.py. The generated allowlist is
// shared with the platform; this job never accepts arbitrary workload/repository pairs.
def allowed = __ROLLBACK_ALLOWLIST__
pipeline {
  agent any
  options { skipDefaultCheckout(true); disableConcurrentBuilds(); timeout(time:20, unit:'MINUTES'); timestamps(); buildDiscarder(logRotator(numToKeepStr:'100')) }
  parameters {
    string(name:'NAMESPACE', defaultValue:'')
    string(name:'DEPLOYMENT', defaultValue:'')
    string(name:'CONTAINER', defaultValue:'')
    string(name:'TARGET_IMAGE', defaultValue:'')
    string(name:'EXPECTED_IMAGE', defaultValue:'')
    string(name:'EXPECTED_UID', defaultValue:'')
    string(name:'EXPECTED_VERSION', defaultValue:'')
    string(name:'RELEASE_ID', defaultValue:'')
    booleanParam(name:'CHECK_ONLY', defaultValue:false, description:'仅验证目标及当前状态，不执行镜像替换')
  }
  environment { KUBECONFIG='/var/lib/jenkins/.kube/config' }
  stages {
    stage('检查回滚目标') {
      steps {
        script {
          def entry=allowed[params.NAMESPACE+'/'+params.DEPLOYMENT]
          if(!entry || entry.container!=params.CONTAINER) error('工作负载不在回滚登记范围')
          def prefix=entry.repository+'@'
          if(!params.TARGET_IMAGE.startsWith(prefix) || !(params.TARGET_IMAGE.substring(prefix.length()) ==~ /sha256:[a-f0-9]{64}/)) error('目标必须是关联仓库的固定镜像摘要')
          def old=params.EXPECTED_IMAGE
          def oldTag=old.startsWith(entry.repository+':') && (old.substring(entry.repository.length()+1) ==~ /[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}/)
          def oldDigest=old.startsWith(prefix) && (old.substring(prefix.length()) ==~ /sha256:[a-f0-9]{64}/)
          if(!oldTag && !oldDigest) error('当前镜像参数无效')
          if(!(params.EXPECTED_UID ==~ /[A-Za-z0-9-]{20,64}/) || !(params.EXPECTED_VERSION ==~ /[0-9]+/)) error('工作负载校验信息无效')
          if(!(params.RELEASE_ID ==~ /[A-Za-z0-9_-]{12,100}/)) error('缺少平台请求编号')
          currentBuild.description=params.NAMESPACE+'/'+params.DEPLOYMENT+' · '+params.RELEASE_ID
        }
        sh '''set -eu
          state=$(kubectl -n "$NAMESPACE" get deployment "$DEPLOYMENT" -o 'jsonpath={.metadata.uid}{"|"}{.metadata.resourceVersion}{"|"}{.spec.template.spec.containers[*].name}{"|"}{.spec.template.spec.containers[0].image}{"|"}{.spec.paused}{"|"}{.spec.template.spec.initContainers[*].name}')
          expected="$EXPECTED_UID|$EXPECTED_VERSION|$CONTAINER|$EXPECTED_IMAGE"
          if [ "$state" != "$expected||" ] && [ "$state" != "$expected|false|" ]; then
            echo '工作负载已变化、已暂停或容器范围不匹配，请重新核对回滚方案' >&2; exit 1
          fi
          kubectl -n "$NAMESPACE" get deployment "$DEPLOYMENT" -o 'jsonpath={.spec.replicas}' > before-replicas.txt
        '''
      }
    }
    stage('替换指定镜像') {
      steps {
        sh '''set -eu
          printf '[{"op":"test","path":"/metadata/uid","value":"%s"},{"op":"test","path":"/metadata/resourceVersion","value":"%s"},{"op":"test","path":"/spec/template/spec/containers/0/image","value":"%s"},{"op":"replace","path":"/spec/template/spec/containers/0/image","value":"%s"}]' "$EXPECTED_UID" "$EXPECTED_VERSION" "$EXPECTED_IMAGE" "$TARGET_IMAGE" > image-patch.json
          if [ "${CHECK_ONLY:-false}" = true ]; then
            kubectl -n "$NAMESPACE" patch deployment "$DEPLOYMENT" --type=json --patch-file=image-patch.json --dry-run=server -o name
          else
            kubectl -n "$NAMESPACE" patch deployment "$DEPLOYMENT" --type=json --patch-file=image-patch.json
          fi
        '''
      }
    }
    stage('验证副本与版本') {
      when { expression { !params.CHECK_ONLY } }
      steps {
        sh '''set -eu
          kubectl -n "$NAMESPACE" rollout status deployment/"$DEPLOYMENT" --timeout=600s
          state=$(kubectl -n "$NAMESPACE" get deployment "$DEPLOYMENT" -o 'jsonpath={.metadata.uid}{"|"}{.spec.template.spec.containers[0].image}{"|"}{.spec.replicas}{"|"}{.status.updatedReplicas}{"|"}{.status.availableReplicas}')
          replicas=$(cat before-replicas.txt)
          test "$state" = "$EXPECTED_UID|$TARGET_IMAGE|$replicas|$replicas|$replicas"
        '''
      }
    }
  }
  post { always { sh 'rm -f before-replicas.txt image-patch.json' } }
}
