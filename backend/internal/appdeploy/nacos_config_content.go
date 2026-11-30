package appdeploy

import (
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var yamlErrorLine = regexp.MustCompile(`\bline ([0-9]+)\b`)

func NacosConfigFormat(dataID, fallback string) string {
	switch strings.ToLower(path.Ext(dataID)) {
	case ".yaml", ".yml":
		return "yaml"
	case ".properties":
		return "properties"
	}
	switch strings.ToLower(fallback) {
	case "", "yml":
		return "yaml"
	default:
		return strings.ToLower(fallback)
	}
}

// ValidateNacosConfigContent checks all YAML documents and duplicate mapping
// keys. Parser messages can include values, so expose only the line number.
func ValidateNacosConfigContent(content, format string) error {
	if format != "yaml" {
		return nil
	}
	decoder := yaml.NewDecoder(strings.NewReader(content))
	for {
		var document any
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			if match := yamlErrorLine.FindStringSubmatch(err.Error()); len(match) > 1 {
				return fmt.Errorf("YAML 第 %s 行附近格式无效，请检查缩进、引号和重复键", match[1])
			}
			return fmt.Errorf("YAML 格式无效，请检查缩进、引号和重复键")
		}
	}
}
