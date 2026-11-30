package appdeploy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"k3s-ops/backend/internal/jenkinsxml"
)

// ResourceIdentityLabels changes only Kubernetes identity labels; application
// environment, Nacos service identities, configuration references and images stay intact.
func ResourceIdentityLabels(s Spec, previous map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range previous {
		out[k] = v
	}
	out["app.kubernetes.io/name"] = s.Name
	out["app.kubernetes.io/managed-by"] = "k3s-ops"
	out["k3s-ops.io/business"] = s.Business
	out["k3s-ops.io/deployment-id"] = managedID(s)
	return out
}

func PipelineDisabled(raw string) (bool, error) {
	var v struct {
		Disabled bool `xml:"disabled"`
	}
	if xml.Unmarshal(jenkinsxml.Compatible(raw), &v) != nil {
		return false, fmt.Errorf("流水线 XML 无效")
	}
	return v.Disabled, nil
}

// SetPipelineDisabled preserves Jenkins job properties and history.
func SetPipelineDisabled(raw string, disabled bool) (string, error) {
	value := "false"
	if disabled {
		value = "true"
	}
	return replacePipelineElement(raw, "disabled", value)
}
func replacePipelineElement(raw, field, value string) (string, error) {
	data := jenkinsxml.Compatible(raw)
	d := xml.NewDecoder(bytes.NewReader(data))
	stack := []string{}
	start, end := int64(-1), int64(-1)
	rootEnd := int64(-1)
	for {
		before := d.InputOffset()
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch v := token.(type) {
		case xml.StartElement:
			stack = append(stack, v.Name.Local)
			if strings.Join(stack, "/") == "flow-definition/"+field {
				start = d.InputOffset()
			}
		case xml.EndElement:
			if strings.Join(stack, "/") == "flow-definition/"+field {
				end = before
			}
			if strings.Join(stack, "/") == "flow-definition" {
				rootEnd = before
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(value)); err != nil {
		return "", err
	}
	if start >= 0 && end >= start {
		return string(data[:start]) + escaped.String() + string(data[end:]), nil
	}
	if rootEnd < 0 {
		return "", fmt.Errorf("缺少流水线根节点")
	}
	return string(data[:rootEnd]) + "<" + field + ">" + escaped.String() + "</" + field + ">" + string(data[rootEnd:]), nil
}

// MigratePipeline replaces validated managed manifests and fixed resource targets.
// Repositories, Git URLs, credentials, parameters and unrelated XML are preserved.
func MigratePipeline(raw string, before Spec, newName, displayName string, workload []byte, network []NetworkResource) (string, error) {
	if _, err := ReadManagedManifest(raw, before); err != nil {
		return "", err
	}
	oldNetwork, err := ReadManagedNetwork(raw, before)
	if err != nil {
		return "", err
	}
	if len(oldNetwork) != len(network) {
		return "", fmt.Errorf("流水线访问资源与迁移计划不一致")
	}
	after := before
	after.Name = newName
	if err := validateManagedManifest(workload, after); err != nil {
		return "", err
	}
	script, _, _, err := pipelineScript(raw)
	if err != nil {
		return "", err
	}
	script = managedWorkloadFile.ReplaceAllString(script, "writeFile file:'workload.b64', text:'"+base64.StdEncoding.EncodeToString(workload)+"'")
	index := 0
	script = managedNetworkFile.ReplaceAllStringFunc(script, func(original string) string {
		if index >= len(network) {
			return original
		}
		i := index
		index++
		return fmt.Sprintf("writeFile file:'network-%d.b64', text:'%s'", i, base64.StdEncoding.EncodeToString(network[i].JSON))
	})
	// The quoted resource-name tokens are separate from repository/source literals.
	script = strings.ReplaceAll(script, "'"+before.Kind+"' '"+before.Name+"'", "'"+before.Kind+"' '"+newName+"'")
	script = strings.ReplaceAll(script, "'"+before.Kind+"/"+before.Name+"'", "'"+before.Kind+"/"+newName+"'")
	script = strings.ReplaceAll(script, "'"+before.Namespace+"/"+before.Name+" · '", "'"+before.Namespace+"/"+newName+" · '")
	script = strings.ReplaceAll(script, managedID(before), managedID(after))
	for i, old := range oldNetwork {
		if old.Kind != network[i].Kind {
			return "", fmt.Errorf("访问资源类型变化")
		}
		script = strings.ReplaceAll(script, "'"+old.Kind+"' '"+old.Name+"'", "'"+old.Kind+"' '"+network[i].Name+"'")
	}
	next, err := replacePipelineScript(raw, script)
	if err != nil {
		return "", err
	}
	next, err = replacePipelineElement(next, "description", "由 K3s Ops 部署向导生成 · "+after.Business+" / "+after.Namespace+" / "+after.Name+" · 资源名称迁移")
	if err != nil {
		return "", err
	}
	if displayName == "" {
		displayName = newName
	}
	next, err = replacePipelineElement(next, "displayName", displayName+" · "+newName)
	if err != nil {
		return "", err
	}
	if _, err = ReadManagedManifest(next, after); err != nil {
		return "", err
	}
	if _, err = ReadManagedNetwork(next, after); err != nil {
		return "", err
	}
	// Ensure all embedded JSON was validated before allowing an external update.
	for _, r := range network {
		if !json.Valid(r.JSON) {
			return "", fmt.Errorf("访问资源格式无效")
		}
	}
	return SetPipelineDisabled(next, true)
}
