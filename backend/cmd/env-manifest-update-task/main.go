package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
)

// Task-local adapter uses the same metadata rules as the platform editor.
func main() {
	var input struct {
		Manifest    json.RawMessage `json:"manifest"`
		Live        json.RawMessage `json:"live"`
		Spec        appdeploy.Spec  `json:"spec"`
		Env         []corev1.EnvVar `json:"env"`
		AppliedHash string          `json:"appliedHash"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		panic(err)
	}
	input.Spec.RuntimeAppliedHash = input.AppliedHash
	edits := []appdeploy.EnvironmentEdit{}
	var doc map[string]any
	if err := json.Unmarshal(input.Manifest, &doc); err != nil {
		panic(err)
	}
	container := doc["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	name := container["name"].(string)
	for _, v := range input.Env {
		edits = append(edits, appdeploy.EnvironmentEdit{Container: name, Name: v.Name, Variable: v})
	}
	updated, err := appdeploy.UpdateManagedEnvironment(input.Manifest, input.Spec, edits)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err = json.Unmarshal(updated, &doc); err != nil {
		panic(err)
	}
	var live map[string]any
	if err = json.Unmarshal(input.Live, &live); err != nil {
		panic(err)
	}
	liveTemplate := live["spec"].(map[string]any)["template"].(map[string]any)
	if meta, ok := liveTemplate["metadata"].(map[string]any); ok {
		if annotations, ok := meta["annotations"].(map[string]any); ok {
			if checksum, ok := annotations["k3s-ops.io/connections-config-hash"]; ok {
				template := doc["spec"].(map[string]any)["template"].(map[string]any)
				metadata, ok := template["metadata"].(map[string]any)
				if !ok {
					metadata = map[string]any{}
					template["metadata"] = metadata
				}
				values, ok := metadata["annotations"].(map[string]any)
				if !ok {
					values = map[string]any{}
					metadata["annotations"] = values
				}
				values["k3s-ops.io/connections-config-hash"] = checksum
			}
		}
	}
	container = doc["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	derived := map[string]bool{}
	for _, v := range input.Env {
		if strings.Contains(v.Value, "$(") {
			derived[v.Name] = true
		}
	}
	first, last := []any{}, []any{}
	for _, v := range container["env"].([]any) {
		if derived[v.(map[string]any)["name"].(string)] {
			last = append(last, v)
		} else {
			first = append(first, v)
		}
	}
	container["env"] = append(first, last...)
	updated, _ = json.Marshal(doc)
	settings, err := appdeploy.ReadRuntimeSettings(updated)
	if err != nil {
		panic(err)
	}
	hash := appdeploy.Hash(settings)
	metadata := doc["metadata"].(map[string]any)
	annotations, ok := metadata["annotations"].(map[string]any)
	if !ok {
		annotations = map[string]any{}
		metadata["annotations"] = annotations
	}
	annotations[appdeploy.RuntimeSettingsAnnotation] = hash
	updated, _ = json.Marshal(doc)
	liveSettings, err := appdeploy.ReadRuntimeSettings(input.Live)
	if err != nil {
		panic(err)
	}
	json.NewEncoder(os.Stdout).Encode(map[string]any{"manifest": json.RawMessage(updated), "desiredRuntimeHash": hash, "liveRuntimeMatches": appdeploy.Hash(liveSettings) == hash})
}
