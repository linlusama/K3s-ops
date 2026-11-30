package api

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type applicationDatabasePreset struct {
	JDBCPrefix     string `json:"jdbcPrefix"`
	Username       string `json:"username"`
	PasswordSecret string `json:"passwordSecret"`
	PasswordKey    string `json:"passwordKey"`
}

type databasePresetReference struct {
	Username       string `json:"username"`
	PasswordSecret string `json:"passwordSecret"`
	PasswordKey    string `json:"passwordKey"`
}

func (s *Server) deploymentDatabasePreset(c *gin.Context, ctx context.Context, namespace string, required []string) *applicationDatabasePreset {
	if !slices.ContainsFunc(required, func(name string) bool {
		return name == "DB_NAME" || name == "DB_JDBC_URL" || name == "DB_USERNAME" || name == "DB_PASSWORD"
	}) {
		return nil
	}
	var references map[string]databasePresetReference
	if json.Unmarshal([]byte(os.Getenv("K3SOPS_APPDEPLOY_DB_PRESETS")), &references) != nil {
		return nil
	}
	ref, ok := references[namespace]
	if !ok || strings.TrimSpace(ref.Username) == "" || strings.ContainsAny(ref.Username, "\r\n\x00") ||
		len(validation.IsDNS1123Subdomain(ref.PasswordSecret)) != 0 || len(validation.IsConfigMapKey(ref.PasswordKey)) != 0 {
		return nil
	}
	// A preset is a shortcut for an existing reference, subject to the same
	// scope as the explicit Secret reference checked during preview and submit.
	grant := s.accessScope(c)
	if grant.Restricted() && !s.newRequestScope(grant).allowed("secret", namespace, ref.PasswordSecret) {
		return nil
	}
	defaults, err := applicationEnvironmentDefaults()
	if err != nil {
		return nil
	}
	var host, port string
	for _, field := range defaults[namespace] {
		if field.Name != "DB_HOST" && field.Name != "DB_PORT" {
			continue
		}
		var value string
		switch field.Source {
		case "value":
			value = field.Value
		case "configmap":
			cm, err := s.clientset.CoreV1().ConfigMaps(namespace).Get(ctx, field.Resource, metav1.GetOptions{})
			if err == nil {
				value = cm.Data[field.Key]
			}
		}
		if field.Name == "DB_HOST" {
			host = strings.TrimSpace(value)
		} else {
			port = strings.TrimSpace(value)
		}
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 ||
		(net.ParseIP(host) == nil && len(validation.IsDNS1123Subdomain(host)) != 0) {
		return nil
	}
	secret, err := s.clientset.CoreV1().Secrets(namespace).Get(ctx, ref.PasswordSecret, metav1.GetOptions{})
	if err != nil || secret.Type != corev1.SecretTypeOpaque || len(secret.Data[ref.PasswordKey]) == 0 {
		return nil
	}
	return &applicationDatabasePreset{
		JDBCPrefix: "jdbc:mysql://" + net.JoinHostPort(host, port) + "/",
		Username:   ref.Username, PasswordSecret: ref.PasswordSecret, PasswordKey: ref.PasswordKey,
	}
}
