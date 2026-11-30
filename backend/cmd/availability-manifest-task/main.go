// Task adapter keeps managed runtime fingerprints consistent with a reviewed
// availability-only manifest update. It is not exposed as an HTTP endpoint.
package main

import (
	"encoding/json"
	"k3s-ops/backend/internal/appdeploy"
	"os"
)

func main() {
	var doc map[string]any
	if err := json.NewDecoder(os.Stdin).Decode(&doc); err != nil {
		panic(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	settings, err := appdeploy.ReadRuntimeSettings(raw)
	if err != nil {
		panic(err)
	}
	hash := appdeploy.Hash(settings)
	meta := doc["metadata"].(map[string]any)
	annotations, ok := meta["annotations"].(map[string]any)
	if !ok {
		annotations = map[string]any{}
		meta["annotations"] = annotations
	}
	annotations[appdeploy.RuntimeSettingsAnnotation] = hash
	json.NewEncoder(os.Stdout).Encode(map[string]any{"manifest": doc, "runtimeHash": hash})
}
