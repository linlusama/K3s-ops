// Package pipelinelayout owns the server-selected Jenkins directory and naming policy.
package pipelinelayout

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

var folders = map[string][]string{
	"common": {"common", "Public", "GroupAccount"}, "cyan": {"COURSEAPP"}, "gold": {"SHOPAPP"},
	"orange": {"PORTALAPP"}, "red": {"SUPPORTAPP"}, "educhain": {"educhain"}, "cui": {"CUI"},
	"learning": {"LearningCenter"}, "study": {"Demo"}, "distribution": {"DISTRIBUTION"}, "python": {"python"},
	"middleware": {"common"}, "platform": {"common"},
}
var jobName = regexp.MustCompile(`^[A-Z0-9]+(?:-[A-Z0-9]+)*-(?:BE|FE)-K8S$`)
var folderName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)

func folderOverrides() (map[string][]string, error) {
	raw := os.Getenv("K3SOPS_JENKINS_FOLDERS")
	if raw == "" {
		return nil, nil
	}
	var overrides map[string][]string
	if err := json.Unmarshal([]byte(raw), &overrides); err != nil {
		return nil, fmt.Errorf("K3SOPS_JENKINS_FOLDERS 必须是业务到 Jenkins 文件夹数组的 JSON 映射")
	}
	for business, names := range overrides {
		if business == "" || len(names) == 0 {
			return nil, fmt.Errorf("K3SOPS_JENKINS_FOLDERS 缺少业务或文件夹名称")
		}
		for _, name := range names {
			if !folderName.MatchString(name) {
				return nil, fmt.Errorf("K3SOPS_JENKINS_FOLDERS 中的文件夹名称无效")
			}
		}
	}
	return overrides, nil
}

func ValidateSettings() error {
	_, err := folderOverrides()
	return err
}

func Folders(business string) []string {
	overrides, err := folderOverrides()
	if err != nil {
		return nil
	}
	if names, ok := overrides[business]; ok {
		return names
	}
	return append([]string{}, folders[business]...)
}

func Valid(job string) bool {
	parts := strings.Split(job, "/")
	if len(parts) != 2 || !jobName.MatchString(parts[1]) {
		return false
	}
	overrides, err := folderOverrides()
	if err != nil {
		return false
	}
	for _, vs := range overrides {
		for _, folder := range vs {
			if parts[0] == folder {
				return true
			}
		}
	}
	for business, vs := range folders {
		if _, overridden := overrides[business]; overridden {
			continue
		}
		for _, folder := range vs {
			if parts[0] == folder {
				return true
			}
		}
	}
	return false
}
func Allowed(business, namespace, job string) bool {
	if !Valid(job) {
		return false
	}
	parts := strings.Split(job, "/")
	for _, f := range Folders(business) {
		if parts[0] == f && strings.HasPrefix(parts[1], strings.ToUpper(namespace)+"-") {
			return true
		}
	}
	return false
}
func View(namespace string) string { return strings.ToUpper(namespace) }
func Path(business, namespace, name string, frontend bool) string {
	fs := Folders(business)
	if len(fs) == 0 {
		return ""
	}
	stem := strings.ToUpper(name)
	for _, r := range [][2]string{{"SHOPAPP-", "SHOP-APP-"}, {"COURSEAPP-", "COURSE-APP-"}, {"SUPPORTAPP-", "SUPPORT-APP-"}, {"STUDYAPP-", "STUDY-APP-"}, {"LEARNINGCENTER-", "LEARNING-CENTER-"}, {"EDU-CHAIN-", "EDUCHAIN-"}} {
		if strings.HasPrefix(stem, r[0]) {
			stem = r[1] + strings.TrimPrefix(stem, r[0])
			break
		}
	}
	if strings.Contains(stem, "-FE-") {
		parts := strings.SplitN(stem, "-FE-", 2)
		stem = parts[0] + "-" + parts[1] + "-FE"
		frontend = true
	}
	if strings.Contains(stem, "-BE-") {
		parts := strings.SplitN(stem, "-BE-", 2)
		stem = parts[0] + "-" + parts[1] + "-BE"
	}
	if !strings.HasSuffix(stem, "-FE") && !strings.HasSuffix(stem, "-BE") {
		if frontend {
			stem += "-FE"
		} else {
			stem += "-BE"
		}
	}
	return fs[0] + "/" + View(namespace) + "-" + stem + "-K8S"
}

// New applications have an explicit type. A frontend-looking resource name
// must not silently turn a selected backend into an FE pipeline (or vice versa).
// Keep Path's legacy naming behavior for applications created before this field.
func PathForType(business, namespace, name, applicationType string) string {
	role := "BE"
	if applicationType == "frontend" {
		role = "FE"
	}
	fs := Folders(business)
	if len(fs) == 0 {
		return ""
	}
	stem := strings.ToUpper(name)
	for _, r := range [][2]string{{"SHOPAPP-", "SHOP-APP-"}, {"SHOPAPP-", "SHOP-APP-"}, {"SHOP-APP-", "SHOP-APP-"}, {"COURSEAPP-", "COURSE-APP-"}, {"SUPPORTAPP-", "SUPPORT-APP-"}, {"STUDYAPP-", "STUDY-APP-"}, {"LEARNINGCENTER-", "LEARNING-CENTER-"}, {"EDU-CHAIN-", "EDUCHAIN-"}} {
		if strings.HasPrefix(stem, r[0]) {
			stem = r[1] + strings.TrimPrefix(stem, r[0])
			break
		}
	}
	if strings.Contains(stem, "-"+role+"-") {
		parts := strings.SplitN(stem, "-"+role+"-", 2)
		stem = parts[0] + "-" + parts[1] + "-" + role
	}
	if !strings.HasSuffix(stem, "-"+role) {
		stem += "-" + role
	}
	return fs[0] + "/" + View(namespace) + "-" + stem + "-K8S"
}
