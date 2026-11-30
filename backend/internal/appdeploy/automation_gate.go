package appdeploy

import (
	"fmt"
	"strings"
)

const AutomationGateMarker = "K3S_OPS_AUTOMATION_GATE_V2"
const automationParameters = `
    string(name:'OPS_MCP_PLAN_ID', defaultValue:'', description:'Ops MCP 发布计划编号')
    password(name:'OPS_MCP_GATE_TOKEN', defaultValue:'', description:'单次任务部署许可，不是开发者个人 Token')
    string(name:'OPS_MCP_GATE_URL', defaultValue:'', description:'Ops 部署前权限复查地址')
    string(name:'EXPECTED_COMMIT_SHA', defaultValue:'', description:'Ops 计划绑定的完整 Git 提交')
`
const automationCommitCheck = `
            if(params.EXPECTED_COMMIT_SHA && (!(params.EXPECTED_COMMIT_SHA ==~ /[a-f0-9]{40}|[a-f0-9]{64}/) || env.SOURCE_COMMIT != params.EXPECTED_COMMIT_SHA)) error('Git 提交已变化，与 Ops 发布计划不一致')`
const automationGateStage = `    // K3S_OPS_AUTOMATION_GATE_V2
    stage('Ops 部署前权限复查') {
      when { expression { params.OPS_MCP_PLAN_ID && !params.CHECK_ONLY } }
      steps {
        sh '''set +x
          set -eu
          umask 077
          test -n "$OPS_MCP_GATE_TOKEN"
          case "$OPS_MCP_PLAN_ID" in plan_[a-f0-9]*) ;; *) echo 'Ops 计划编号无效'; exit 1;; esac
          case "$OPS_MCP_GATE_URL" in
            http://*) gate_protocol='=http'; set -- ;;
            https://*) gate_protocol='=https'; set -- --cacert "${JENKINS_HOME:?}/.ops-mcp/ops-ca.pem" ;;
            *) echo 'Ops 部署门禁地址无效'; exit 1 ;;
          esac
          gate_dir=$(mktemp -d)
          trap 'rm -rf "$gate_dir"' EXIT HUP INT TERM
          printf '{"planId":"%s","permit":"%s","buildNumber":%s,"commit":"%s","image":"%s"}' "$OPS_MCP_PLAN_ID" "$OPS_MCP_GATE_TOKEN" "$BUILD_NUMBER" "${SOURCE_COMMIT:-}" "${DEPLOY_IMAGE:-$IMAGE_REFERENCE}" > "$gate_dir/request.json"
          code=$(curl --silent --show-error --connect-timeout 5 --max-time 25 --proto "$gate_protocol" "$@" -H 'Content-Type: application/json' --data-binary "@$gate_dir/request.json" --output "$gate_dir/result.json" --write-out '%{http_code}' "$OPS_MCP_GATE_URL")
          test "$code" = 200 || { echo "Ops 部署授权未通过（HTTP $code），停止部署"; exit 1; }
          grep -Eq '"allowed"[[:space:]]*:[[:space:]]*true' "$gate_dir/result.json" || { echo 'Ops 未返回部署许可'; exit 1; }
          echo 'Ops 部署前权限复查通过'
        '''
      }
    }
`

const automationParametersV1 = `
    string(name:'OPS_MCP_PLAN_ID', defaultValue:'', description:'Ops MCP 发布计划编号')
    password(name:'OPS_MCP_GATE_TOKEN', defaultValue:'', description:'单次任务部署许可，不是开发者个人 Token')
    string(name:'OPS_MCP_GATE_URL', defaultValue:'', description:'Ops 部署前权限复查 HTTPS 地址')
    string(name:'EXPECTED_COMMIT_SHA', defaultValue:'', description:'Ops 计划绑定的完整 Git 提交')
`
const automationGateStageV1 = `    // K3S_OPS_AUTOMATION_GATE_V1
    stage('Ops 部署前权限复查') {
      when { expression { params.OPS_MCP_PLAN_ID && !params.CHECK_ONLY } }
      steps {
        sh '''set +x
          set -eu
          umask 077
          test -n "$OPS_MCP_GATE_TOKEN"
          case "$OPS_MCP_PLAN_ID" in plan_[a-f0-9]*) ;; *) echo 'Ops 计划编号无效'; exit 1;; esac
          case "$OPS_MCP_GATE_URL" in https://*) ;; *) echo 'Ops 部署门禁必须使用 HTTPS'; exit 1;; esac
          gate_dir=$(mktemp -d)
          trap 'rm -rf "$gate_dir"' EXIT HUP INT TERM
          printf '{"planId":"%s","permit":"%s","buildNumber":%s,"commit":"%s","image":"%s"}' "$OPS_MCP_PLAN_ID" "$OPS_MCP_GATE_TOKEN" "$BUILD_NUMBER" "${SOURCE_COMMIT:-}" "${DEPLOY_IMAGE:-$IMAGE_REFERENCE}" > "$gate_dir/request.json"
          code=$(curl --silent --show-error --connect-timeout 5 --max-time 25 --proto '=https' --cacert "${JENKINS_HOME:?}/.ops-mcp/ops-ca.pem" -H 'Content-Type: application/json' --data-binary "@$gate_dir/request.json" --output "$gate_dir/result.json" --write-out '%{http_code}' "$OPS_MCP_GATE_URL")
          test "$code" = 200 || { echo "Ops 部署授权未通过（HTTP $code），停止部署"; exit 1; }
          grep -Eq '"allowed"[[:space:]]*:[[:space:]]*true' "$gate_dir/result.json" || { echo 'Ops 未返回部署许可'; exit 1; }
          echo 'Ops 部署前权限复查通过'
        '''
      }
    }
`

func addAutomationGate(script string) (string, error) {
	if strings.Contains(script, "K3S_OPS_AUTOMATION_GATE_V1") {
		if strings.Count(script, automationGateStageV1) != 1 {
			return "", fmt.Errorf("旧版 MCP 部署门禁已被手工修改")
		}
		script = strings.Replace(script, automationGateStageV1, automationGateStage, 1)
		script = strings.Replace(script, automationParametersV1, automationParameters, 1)
	}

	if strings.Contains(script, AutomationGateMarker) {
		if !strings.Contains(script, automationGateStage) {
			return "", fmt.Errorf("MCP 部署门禁已被手工修改")
		}
		return script, nil
	}
	if strings.Count(script, "  parameters {") != 1 || strings.Count(script, "    stage('部署应用')") != 1 {
		return "", fmt.Errorf("流水线结构不支持 MCP 部署门禁")
	}
	script = strings.Replace(script, "  parameters {", "  parameters {"+automationParameters, 1)
	if strings.Contains(script, "env.SOURCE_COMMIT=sh(") {
		needle := "            if(!(env.SOURCE_COMMIT ==~ /[a-f0-9]{40}|[a-f0-9]{64}/)) error('无法确定 Git 提交版本')"
		if strings.Count(script, needle) != 1 {
			return "", fmt.Errorf("Git 提交校验位置不唯一")
		}
		script = strings.Replace(script, needle, needle+automationCommitCheck, 1)
	}
	return strings.Replace(script, "    stage('部署应用')", automationGateStage+"    stage('部署应用')", 1), nil
}
func HasAutomationGate(raw string, s Spec) bool {
	if _, e := ReadManagedManifest(raw, s); e != nil {
		return false
	}
	script, e := PipelineScript(raw)
	return e == nil && strings.Count(script, AutomationGateMarker) == 1 && strings.Index(script, AutomationGateMarker) < strings.Index(script, "stage('部署应用')") && strings.Contains(script, automationGateStage) && strings.Contains(script, "name:'OPS_MCP_GATE_TOKEN'") && (!strings.Contains(script, "env.SOURCE_COMMIT=sh(") || strings.Contains(script, automationCommitCheck))
}

// UpgradeAutomationGate changes only a proven fixed-target managed pipeline.
// Original credentials, defaults, SCM/build commands and unrelated XML survive.
func UpgradeAutomationGate(raw string, s Spec) (string, error) {
	if _, e := ReadManagedManifest(raw, s); e != nil {
		return "", e
	}
	script, e := PipelineScript(raw)
	if e != nil {
		return "", e
	}
	updated, e := addAutomationGate(script)
	if e != nil {
		return "", e
	}
	result, e := replacePipelineScript(raw, updated)
	if e != nil {
		return "", e
	}
	if strings.Contains(result, "<name>OPS_MCP_PLAN_ID</name>") {
		return result, nil
	}
	definitions := ""
	for _, name := range []string{"OPS_MCP_PLAN_ID", "OPS_MCP_GATE_URL", "EXPECTED_COMMIT_SHA"} {
		definitions += "<hudson.model.StringParameterDefinition><name>" + name + "</name><defaultValue></defaultValue></hudson.model.StringParameterDefinition>"
	}
	definitions += "<hudson.model.PasswordParameterDefinition><name>OPS_MCP_GATE_TOKEN</name><defaultValue></defaultValue></hudson.model.PasswordParameterDefinition>"
	if strings.Count(result, "</parameterDefinitions>") != 1 {
		return "", fmt.Errorf("Jenkins 参数定义不唯一")
	}
	return strings.Replace(result, "</parameterDefinitions>", definitions+"</parameterDefinitions>", 1), nil
}
