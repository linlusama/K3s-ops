package appdeploy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
)

var managedNetworkFile = regexp.MustCompile(`writeFile file:'(network-[0-9]+)\.b64', text:'([A-Za-z0-9+/=]+)'`)

func validateManagedIngress(raw []byte, s Spec) error {
	var doc struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name      string            `json:"name"`
			Namespace string            `json:"namespace"`
			Labels    map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Kind != "Ingress" || doc.Metadata.Name != s.Name || doc.Metadata.Namespace != s.Namespace || doc.Metadata.Labels["k3s-ops.io/business"] != s.Business || doc.Metadata.Labels["k3s-ops.io/deployment-id"] != managedID(s) || doc.Metadata.Labels["app.kubernetes.io/managed-by"] != "k3s-ops" {
		return fmt.Errorf("Ingress 模板与应用、业务或命名空间归属不匹配")
	}
	return nil
}

func managedIngressFile(raw string, s Spec) ([]int, []byte, error) {
	if _, err := ReadManagedManifest(raw, s); err != nil {
		return nil, nil, err
	}
	script, _, _, _ := pipelineScript(raw)
	var selected []int
	var manifest []byte
	files := map[string]bool{}
	for _, hit := range managedNetworkFile.FindAllStringSubmatchIndex(script, -1) {
		file := script[hit[2]:hit[3]]
		if files[file] {
			return nil, nil, fmt.Errorf("流水线包含重复的访问资源文件")
		}
		files[file] = true
		decoded, err := base64.StdEncoding.DecodeString(script[hit[4]:hit[5]])
		if err != nil {
			return nil, nil, fmt.Errorf("访问资源模板不可读取")
		}
		var doc struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(decoded, &doc) != nil {
			return nil, nil, fmt.Errorf("访问资源模板不是有效 JSON")
		}
		if doc.Kind != "Ingress" {
			continue
		}
		if selected != nil {
			return nil, nil, fmt.Errorf("流水线包含多个 Ingress 模板，无法唯一定位")
		}
		if err := validateManagedIngress(decoded, s); err != nil {
			return nil, nil, err
		}
		selected = hit
		manifest = decoded
	}
	if selected == nil {
		return nil, nil, fmt.Errorf("流水线中未找到此应用的 Ingress 模板")
	}
	return selected, manifest, nil
}

func ReadManagedIngress(raw string, s Spec) ([]byte, error) {
	_, manifest, err := managedIngressFile(raw, s)
	return manifest, err
}

// ReplaceManagedIngress changes only the existing Ingress payload. Workload,
// Service, source build, parameters and other Jenkins settings remain intact.
func ReplaceManagedIngress(raw string, s Spec, manifest []byte) (string, error) {
	hit, _, err := managedIngressFile(raw, s)
	if err != nil {
		return "", err
	}
	if err := validateManagedIngress(manifest, s); err != nil {
		return "", err
	}
	script, _, _, _ := pipelineScript(raw)
	updated := script[:hit[4]] + base64.StdEncoding.EncodeToString(manifest) + script[hit[5]:]
	return replacePipelineScript(raw, updated)
}
