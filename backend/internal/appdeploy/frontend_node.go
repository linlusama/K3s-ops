package appdeploy

import (
	_ "embed"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

//go:embed frontend_node_runtime.py
var frontendNodeRuntime string

const frontendNodeMarker = "// k3sops-frontend-node-v1"

var nodeVersionPattern = regexp.MustCompile(`^[1-9][0-9]*(\.(0|[1-9][0-9]*)){0,2}$`)

func NormalizeNodeVersion(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if strings.HasPrefix(value, "node") {
		value = strings.TrimSpace(strings.TrimPrefix(value, "node"))
	} else {
		value = strings.TrimPrefix(value, "v")
	}
	major, err := strconv.Atoi(strings.Split(value, ".")[0])
	if len(value) > 32 || !nodeVersionPattern.MatchString(value) || err != nil || major < 10 || major > 2147483647 {
		return "", fmt.Errorf("Node 版本请填写 node18、18、18.20 或 18.20.8，最低支持 Node 10")
	}
	return value, nil
}

func FrontendNodeParameter(defaultVersion string) string {
	return "string(name:'FRONTEND_NODE_VERSION', defaultValue:" + groovyString(defaultVersion) + ", trim:true, description:'Node.js 构建版本，例如 node18、18 或 18.20.8；有缓存直接使用，缺少时自动下载。留空沿用原构建版本。')"
}

const frontendNodeCondition = "params.FRONTEND_NODE_VERSION?.trim() && !params.CHECK_ONLY && params.mode!='rollback' && !(params.ACTION in ['DEPLOY_EXISTING_IMAGE','NEXUS_JAR_AND_DEPLOY']) && !params.ACTION?.toString()?.startsWith('REPACKAGE')"

// FrontendNodeSetup also supports scripted shared pipelines. The tool directory
// survives the application's checkout/deleteDir and stays local to this build.
func FrontendNodeSetup() string {
	return fmt.Sprintf(`%s
def requestedNode=params.FRONTEND_NODE_VERSION.toString().trim().toLowerCase().replaceFirst(/^(node\s*|v)/, '')
if (!(requestedNode ==~ /[1-9][0-9]*(\.(0|[1-9][0-9]*)){0,2}/) || requestedNode.length()>32 || requestedNode.tokenize('.')[0].toInteger()<10) error('Node 版本无效，请填写 node18、18 或 18.20.8')
def nodeTools=pwd(tmp:true)+'/k3sops-node'
withEnv(['K3SOPS_NODE_REQUEST='+requestedNode,'K3SOPS_NODE_TOOLS='+nodeTools]) {
  sh '''#!/bin/sh
    set -eu
    mkdir -p "$K3SOPS_NODE_TOOLS"
    printf '%%s' '%s' | base64 --decode > "$K3SOPS_NODE_TOOLS/runtime.py"
    python "$K3SOPS_NODE_TOOLS/runtime.py" prepare "$K3SOPS_NODE_REQUEST" "$K3SOPS_NODE_TOOLS" "$WORKSPACE"
  '''
}
def nodeMajor=requestedNode.tokenize('.')[0].toInteger()
def nodeImage='node:'+requestedNode+(nodeMajor>=20 ? '-bookworm-slim' : nodeMajor>=14 ? '-bullseye-slim' : '')
env.K3SOPS_ORIGINAL_NODE_IMAGES=[env.NODE_IMAGE,env.node_image,env.NODE_BUILDER].findAll { it }.join('\n')
env.FRONTEND_NODE_VERSION=requestedNode
env.K3SOPS_FRONTEND_NODE_IMAGE=nodeImage
env.K3SOPS_FRONTEND_NODE_BIN=nodeTools+'/bin'
env.PATH=env.K3SOPS_FRONTEND_NODE_BIN+':'+env.PATH
env.NODE_IMAGE=nodeImage
env.node_image=nodeImage
env.NODE_BUILDER=nodeImage
echo '本次前端构建使用 Node '+requestedNode+'，构建镜像 '+nodeImage
`, frontendNodeMarker, base64.StdEncoding.EncodeToString([]byte(frontendNodeRuntime)))
}

func FrontendNodeStage(scripted bool) string {
	if scripted {
		return "if (" + frontendNodeCondition + ") {\n  stage('选择 Node.js 版本') {\n" + FrontendNodeSetup() + "  }\n}\n"
	}
	return "    stage('选择 Node.js 版本') {\n      when { expression { " + frontendNodeCondition + " } }\n      steps { script {\n" + FrontendNodeSetup() + "      } }\n    }\n"
}

// UpgradeFrontendNodeScript deliberately requires a declarative pipeline. Shared
// scripted entry points call FrontendNodeStage(true) in their own node context.
func UpgradeFrontendNodeScript(script, defaultVersion string) (string, error) {
	if strings.Contains(script, frontendNodeMarker) {
		start := strings.Index(script, frontendNodeMarker)
		last := "echo '本次前端构建使用 Node '+requestedNode+'，构建镜像 '+nodeImage\n"
		end := strings.Index(script[start:], last)
		if end < 0 || strings.Count(script, frontendNodeMarker) != 1 {
			return "", fmt.Errorf("Node 版本选择工具段不完整，请核对流水线")
		}
		return script[:start] + FrontendNodeSetup() + script[start+end+len(last):], nil
	}
	stages := regexp.MustCompile(`(?m)^([ \t]*)stages\s*\{`)
	where := stages.FindStringIndex(script)
	if where == nil {
		return "", fmt.Errorf("前端流水线缺少 stages 入口")
	}
	script = script[:where[1]] + "\n" + FrontendNodeStage(false) + script[where[1]:]
	if !strings.Contains(script, "name:'FRONTEND_NODE_VERSION'") && !strings.Contains(script, "name: 'FRONTEND_NODE_VERSION'") {
		parameters := regexp.MustCompile(`(?m)^([ \t]*)parameters\s*\{`)
		if at := parameters.FindStringIndex(script); at != nil {
			script = script[:at[1]] + "\n    " + FrontendNodeParameter(defaultVersion) + "\n" + script[at[1]:]
		} else {
			at := stages.FindStringIndex(script)
			script = script[:at[0]] + "  parameters {\n    " + FrontendNodeParameter(defaultVersion) + "\n  }\n" + script[at[0]:]
		}
	}
	return script, nil
}

func UpgradeManagedFrontendNodeVersion(raw string, s Spec) (string, error) {
	script, err := PipelineScript(raw)
	if err != nil {
		return "", err
	}
	if !strings.Contains(script, "    FRONTEND_NODE_VERSION=") || !strings.Contains(script, "    SOURCE_URL=") {
		return raw, nil
	}
	if _, err := ReadManagedManifest(raw, s); err != nil {
		return "", err
	}
	version, err := literalValue(script, "FRONTEND_NODE_VERSION")
	if err != nil {
		return "", err
	}
	if selected, e := stringDefault(script, "FRONTEND_NODE_VERSION"); e == nil {
		version = selected
	}
	updated, err := UpgradeFrontendNodeScript(script, version)
	if err != nil {
		return "", err
	}
	if updated != script {
		raw, err = replacePipelineScript(raw, updated)
		if err != nil {
			return "", err
		}
	}
	if !strings.Contains(raw, "<name>FRONTEND_NODE_VERSION</name>") {
		value, _ := xml.Marshal(struct {
			Value   string   `xml:",chardata"`
			XMLName xml.Name `xml:"defaultValue"`
		}{Value: version})
		parameter := "<hudson.model.StringParameterDefinition><name>FRONTEND_NODE_VERSION</name>" + string(value) + "</hudson.model.StringParameterDefinition>"
		if strings.Count(raw, "</parameterDefinitions>") != 1 {
			return "", fmt.Errorf("前端流水线参数入口不唯一")
		}
		raw = strings.Replace(raw, "</parameterDefinitions>", parameter+"</parameterDefinitions>", 1)
	}
	return raw, nil
}
