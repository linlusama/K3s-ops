package k8s

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestBuildRESTConfigUsesKubeconfigPrecedenceAndContext(t *testing.T) {
	dir := t.TempDir()
	writeConfig := func(name, endpoint string) string {
		t.Helper()
		path := filepath.Join(dir, name+".yaml")
		cfg := clientcmdapi.Config{
			CurrentContext: name,
			Clusters:       map[string]*clientcmdapi.Cluster{name: {Server: endpoint}},
			Contexts:       map[string]*clientcmdapi.Context{name: {Cluster: name}},
		}
		if err := clientcmd.WriteToFile(cfg, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first := writeConfig("first", "https://192.0.2.10:6443")
	second := writeConfig("second", "https://192.0.2.20:6443")
	t.Setenv("KUBECONFIG", strings.Join([]string{first, second}, string(os.PathListSeparator)))
	for _, c := range []struct{ path, name, host string }{
		{"", "", "https://192.0.2.10:6443"},
		{"", "second", "https://192.0.2.20:6443"},
		{second, "", "https://192.0.2.20:6443"},
	} {
		cfg, err := BuildRESTConfig(c.path, c.name)
		if err != nil || cfg.Host != c.host {
			t.Fatalf("unexpected context %q from %q: %v", c.name, c.path, err)
		}
	}
	if _, err := BuildRESTConfig(first, "second"); err == nil {
		t.Fatal("explicit kubeconfig was combined with other files")
	}
}
