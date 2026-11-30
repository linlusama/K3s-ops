package api

import (
	"encoding/json"
	"fmt"
	"os"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// Environment writes use a separate namespace-bound identity. The cluster-wide
// observation connection retains its existing read-only permissions.
func (s *Server) environmentWriteClient(namespace string) (kubernetes.Interface, error) {
	if s.environmentWriter != nil {
		return s.environmentWriter(namespace)
	}
	var profiles map[string]string
	if json.Unmarshal([]byte(os.Getenv("K3SOPS_ENVIRONMENT_WRITERS")), &profiles) != nil || profiles[namespace] == "" {
		return nil, fmt.Errorf("此环境尚未接入环境变量写入身份")
	}
	file := profiles[namespace]
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("此环境的写入凭据暂不可用，请联系管理员")
	}
	config, err := clientcmd.LoadFromFile(file)
	if err != nil || config.Contexts[config.CurrentContext] == nil || config.Contexts[config.CurrentContext].Namespace != namespace {
		return nil, fmt.Errorf("写入身份与目标名称空间不一致")
	}
	connection, err := clientcmd.NewDefaultClientConfig(*config, &clientcmd.ConfigOverrides{}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("无法加载此环境的写入身份")
	}
	client, err := kubernetes.NewForConfig(connection)
	if err != nil {
		return nil, fmt.Errorf("无法连接此环境的写入身份")
	}
	return client, nil
}
