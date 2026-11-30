package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var databaseVariableExpansion = regexp.MustCompile(`\$\(([A-Za-z_][A-Za-z0-9_]*)\)`)

type missingDatabaseEnvironment struct {
	names []string
}

func (e *missingDatabaseEnvironment) Error() string {
	return fmt.Sprintf("Nacos 配置引用的数据库环境变量未配置：%s；请在应用环境变量中填写值或选择有效的 Secret/ConfigMap 引用", strings.Join(e.names, "、"))
}

func failDeploymentPlan(c *gin.Context, status int, err error) {
	var missing *missingDatabaseEnvironment
	if errors.As(err, &missing) {
		c.JSON(status, ErrorBody{Error: ErrorDetail{Code: status, Message: err.Error(), MissingEnvironment: missing.names}})
		return
	}
	Fail(c, status, "%s", err)
}

func (s *Server) validateRequiredDatabaseEnvironment(ctx context.Context, spec appdeploy.Spec, required []string) error {
	if len(required) == 0 {
		return nil
	}
	variables := map[string]appdeploy.Env{}
	for _, variable := range spec.Env {
		variables[variable.Name] = variable
	}
	cache := map[string]string{}
	visiting := map[string]bool{}
	var resolve func(string) string
	resolve = func(name string) string {
		if value, exists := cache[name]; exists {
			return value
		}
		variable, exists := variables[name]
		if !exists || visiting[name] {
			return ""
		}
		visiting[name] = true
		defer delete(visiting, name)
		value := ""
		switch variable.Source {
		case "", "value":
			// Match kubelet's ordered expansion and protect escaped dollar signs.
			value = strings.ReplaceAll(variable.Value, "$$", "\x00")
			missing := false
			value = databaseVariableExpansion.ReplaceAllStringFunc(value, func(reference string) string {
				resolved := resolve(reference[2 : len(reference)-1])
				missing = missing || resolved == ""
				return resolved
			})
			value = strings.ReplaceAll(value, "\x00", "$")
			if missing || strings.Contains(value, "${") {
				value = ""
			}
		case "secret":
			secret, err := s.clientset.CoreV1().Secrets(spec.Namespace).Get(ctx, variable.Resource, metav1.GetOptions{})
			if err == nil && secret.Type != corev1.SecretTypeServiceAccountToken {
				value = string(secret.Data[variable.Key])
			}
		case "configmap":
			config, err := s.clientset.CoreV1().ConfigMaps(spec.Namespace).Get(ctx, variable.Resource, metav1.GetOptions{})
			if err == nil {
				value = config.Data[variable.Key]
			}
		}
		cache[name] = value
		return value
	}
	missing := []string{}
	for _, name := range required {
		if strings.TrimSpace(resolve(name)) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		sort.Strings(missing)
		return &missingDatabaseEnvironment{names: missing}
	}
	return nil
}
