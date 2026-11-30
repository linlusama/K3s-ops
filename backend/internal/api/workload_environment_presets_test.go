package api

import (
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
)

func TestEnvironmentShowsOptionalMiddlewarePresetAsUnconfigured(t *testing.T) {
	optional := true
	v := corev1.EnvVar{Name: "DB_JDBC_URL", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: appdeploy.MiddlewareOptionalEnvironmentConfigMap}, Key: "DB_JDBC_URL", Optional: &optional,
	}}}
	row := environmentRow(v, false)
	if row.Source != "value" || row.Value != "" || row.Resource != "" || row.Key != "" || row.Masked || row.Generated {
		t.Fatal("unused preset is not directly editable as an empty field", row)
	}
	v.ValueFrom.ConfigMapKeyRef.Name = "application-settings"
	row = environmentRow(v, false)
	if row.Source != "configmap" || row.Resource != "application-settings" {
		t.Fatal("a real application reference was hidden", row)
	}
}
