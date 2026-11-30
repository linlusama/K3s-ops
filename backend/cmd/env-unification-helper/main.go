package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func main() {
	var request struct {
		Action string            `json:"action"`
		Live   appsv1.Deployment `json:"live"`
		Future appsv1.Deployment `json:"future"`
		Env    []corev1.EnvVar   `json:"env"`
		XML    string            `json:"xml"`
		Spec   appdeploy.Spec    `json:"spec"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		fail(err)
	}
	switch request.Action {
	case "policy":
		before := map[string]corev1.EnvVar{}
		container := request.Live.Spec.Template.Spec.Containers[0]
		for _, v := range container.Env {
			before[v.Name] = v
		}
		edits := []appdeploy.EnvironmentEdit{}
		for _, v := range request.Env {
			if appdeploy.MiddlewareEnvironmentPreset(v) {
				continue
			}
			if _, existed := before[v.Name]; !existed && v.Value == "" && v.ValueFrom == nil {
				continue // Optional blank presets belong to the schema, not a user's saved override.
			}
			managedNacos := request.Live.Annotations["k3s-ops.io/nacos"] != "" || request.Live.Spec.Template.Annotations["k3s-ops.io/nacos"] != ""
			if managedNacos && (appdeploy.ManagedNacosVariable(v.Name) || strings.HasPrefix(v.Name, "NACOS_")) {
				continue // The binding UI owns these fields and must remain able to change them.
			}
			a, _ := json.Marshal(before[v.Name])
			b, _ := json.Marshal(v)
			if string(a) != string(b) {
				edits = append(edits, appdeploy.EnvironmentEdit{Container: container.Name, Name: v.Name, Variable: v})
			}
		}
		annotations, err := appdeploy.UpdateEnvironmentOverrides(request.Live.Annotations,
			request.Live.Namespace, "deployment", request.Live.Name, string(request.Live.UID), edits)
		if err != nil {
			fail(err)
		}
		json.NewEncoder(os.Stdout).Encode(map[string]any{"annotations": annotations, "edits": len(edits)})
	case "job":
		updated, err := appdeploy.UpgradeManagedEnvironmentPersistence(request.XML, request.Spec)
		if err != nil {
			fail(err)
		}
		if request.Future.Name != "" {
			manifest, err := appdeploy.ReadManagedManifest(updated, request.Spec)
			if err != nil {
				fail(err)
			}
			var desired appsv1.Deployment
			if json.Unmarshal(manifest, &desired) != nil || len(desired.Spec.Template.Spec.Containers) != 1 {
				fail(fmt.Errorf("invalid managed container"))
			}
			before, body := map[string]corev1.EnvVar{}, map[string]corev1.EnvVar{}
			for _, v := range request.Live.Spec.Template.Spec.Containers[0].Env {
				before[v.Name] = v
			}
			for _, v := range desired.Spec.Template.Spec.Containers[0].Env {
				body[v.Name] = v
			}
			edits := []appdeploy.EnvironmentEdit{}
			managedNacos := desired.Annotations["k3s-ops.io/nacos"] != "" || desired.Spec.Template.Annotations["k3s-ops.io/nacos"] != ""
			for _, v := range request.Future.Spec.Template.Spec.Containers[0].Env {
				if managedNacos && appdeploy.ManagedNacosVariable(v.Name) {
					continue
				}
				old, exists := body[v.Name]
				a, _ := json.Marshal(old)
				b, _ := json.Marshal(before[v.Name])
				n, _ := json.Marshal(v)
				if string(b) == string(n) {
					continue
				}
				if exists && string(a) != string(b) {
					continue
				} // Retain an independently staged environment edit.
				edits = append(edits, appdeploy.EnvironmentEdit{Container: desired.Spec.Template.Spec.Containers[0].Name, Name: v.Name, Variable: v})
			}
			if len(edits) > 0 {
				manifest, err = appdeploy.UpdateManagedEnvironment(manifest, request.Spec, edits)
				if err != nil {
					fail(err)
				}
				updated, err = appdeploy.ReplaceManagedManifest(updated, request.Spec, manifest)
				if err != nil {
					fail(err)
				}
			}
		}
		updated, err = appdeploy.UpgradeManagedMiddlewareEnvironment(updated, request.Spec)
		if err != nil {
			fail(err)
		}
		json.NewEncoder(os.Stdout).Encode(map[string]any{"xml": updated, "changed": updated != request.XML})
	default:
		fail(fmt.Errorf("unsupported task action"))
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
