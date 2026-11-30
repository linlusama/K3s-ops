package appdeploy

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
)

//go:embed environment_overlay.py
var environmentOverlayScript string

const environmentOverlayMarker = "# K3S_OPS_ENVIRONMENT_PERSISTENCE_V1"
const workloadApplyGuardMarker = "# K3S_OPS_WORKLOAD_APPLY_GUARD_V1"
const workloadPreflightLabel = "工作负载服务端预检"
const workloadDeployLabel = "工作负载部署"

func workloadPreflightCommand(namespace string) string {
	return fmt.Sprintf("kubectl -n '%s' apply --dry-run=server -f workload.json -o name", namespace)
}

func workloadDeployCommand(namespace string) string {
	return fmt.Sprintf("kubectl -n '%s' \"$verb\" -f workload.json", namespace)
}

var environmentOverlayPayload = regexp.MustCompile(`(printf '%s' ')([A-Za-z0-9+/=]+)(' \| base64 --decode > \.ops-environment-overlay\.py)`)

func addEnvironmentPersistence(script string, s Spec) (string, error) {
	if strings.Count(script, environmentOverlayMarker) > 1 {
		return "", fmt.Errorf("流水线的环境变量持久化段不唯一")
	}
	if strings.Contains(script, environmentOverlayMarker) {
		matches := environmentOverlayPayload.FindAllStringSubmatchIndex(script, -1)
		if len(matches) != 1 {
			return "", fmt.Errorf("流水线的环境变量保留脚本不唯一，无法安全升级")
		}
		m := matches[0]
		previous, err := base64.StdEncoding.DecodeString(script[m[4]:m[5]])
		if err != nil || !strings.HasPrefix(string(previous), "# K3s Ops environment persistence v1.") {
			return "", fmt.Errorf("流水线的环境变量保留脚本不是平台生成版本")
		}
		code := base64.StdEncoding.EncodeToString([]byte(environmentOverlayScript))
		return script[:m[4]] + code + script[m[5]:], nil
	}
	anchor := "          " + workloadPreflightCommand(s.Namespace)
	if strings.Count(script, anchor) != 1 {
		return "", fmt.Errorf("发布流水线缺少唯一的环境变量合并位置，暂不能保证重新发布保留修改")
	}
	code := base64.StdEncoding.EncodeToString([]byte(environmentOverlayScript))
	injection := environmentOverlayMarker + "\n          set +x\n          umask 077\n          trap 'rm -f .ops-environment-overlay.py .ops-environment-current.json .ops-environment-error.txt' EXIT\n          printf '%s' '" + code + "' | base64 --decode > .ops-environment-overlay.py\n          env_python=python\n          command -v python3 >/dev/null 2>&1 && env_python=python3\n          if kubectl -n '" + s.Namespace + "' get '" + s.Kind + "' '" + s.Name + "' -o json > .ops-environment-current.json 2>.ops-environment-error.txt; then\n            :\n          else\n            grep -q NotFound .ops-environment-error.txt || { echo '无法核对当前环境变量，停止发布'; exit 1; }\n            rm -f .ops-environment-current.json\n          fi\n          \"$env_python\" .ops-environment-overlay.py workload.json .ops-environment-current.json\n          rm -f .ops-environment-overlay.py .ops-environment-current.json .ops-environment-error.txt\n"
	return strings.Replace(script, anchor, "          "+injection+anchor, 1), nil
}

func configureManagedWorkloadApply(script string, s Spec) (string, error) {
	script, err := addEnvironmentPersistence(script, s)
	if err != nil {
		return "", err
	}
	switch strings.Count(script, workloadApplyGuardMarker) {
	case 2:
		return script, nil
	case 0:
	default:
		return "", fmt.Errorf("流水线的工作负载错误保护段不完整")
	}
	for _, command := range []struct{ shell, label string }{
		{workloadPreflightCommand(s.Namespace), workloadPreflightLabel},
		{workloadDeployCommand(s.Namespace), workloadDeployLabel},
	} {
		line := "          " + command.shell
		if strings.Count(script, line+"\n") != 1 {
			return "", fmt.Errorf("无法确认唯一的%s命令", command.label)
		}
		script = strings.Replace(script, line+"\n", guardedWorkloadCommand(command.shell, command.label), 1)
	}
	return script, nil
}

func workloadCommandBlock(script, command, label string) string {
	if strings.Contains(script, workloadApplyGuardMarker) {
		return guardedWorkloadCommand(command, label)
	}
	return "          " + command + "\n"
}

// kubectl apply can include a complete patch and last-applied document in
// stderr. Keep that output out of Jenkins logs and report only known reasons.
func guardedWorkloadCommand(command, label string) string {
	return fmt.Sprintf(`          %s
          umask 077
          trap 'rm -f .ops-workload-apply-result.txt' EXIT
          if ! %s > .ops-workload-apply-result.txt 2>&1; then
            reason='Kubernetes 拒绝工作负载配置，请查看资源事件'
            if grep -qF '$setElementOrder list' .ops-workload-apply-result.txt; then
              reason='环境变量等合并列表的键或顺序冲突'
            elif grep -qF 'may not be specified when' .ops-workload-apply-result.txt; then
              reason='字段互斥校验失败，请检查 value 与 valueFrom 等相互排斥的设置'
            elif grep -qF 'field is immutable' .ops-workload-apply-result.txt; then
              reason='修改涉及 Kubernetes 不可变字段'
            elif grep -qE 'Error from server [(]Forbidden[)]|is forbidden: [Uu]ser' .ops-workload-apply-result.txt; then
              reason='发布账号缺少目标资源的操作权限'
            elif grep -qE 'Unable to connect to the server|context deadline exceeded|i/o timeout' .ops-workload-apply-result.txt; then
              reason='Kubernetes API 请求失败或超时'
            fi
            echo '%s失败' "$reason" >&2
            exit 1
          fi
          rm -f .ops-workload-apply-result.txt
          echo '%s通过'
`, workloadApplyGuardMarker, command, label, label)
}

func UpgradeManagedEnvironmentPersistence(raw string, s Spec) (string, error) {
	if _, err := ReadManagedManifest(raw, s); err != nil {
		return "", err
	}
	script, _, _, err := pipelineScript(raw)
	if err != nil {
		return "", err
	}
	next, err := configureManagedWorkloadApply(script, s)
	if err != nil {
		return "", err
	}
	if next == script {
		return raw, nil
	}
	return replacePipelineScript(raw, next)
}
