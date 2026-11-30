// Package k8s 封装集群接入：rest 配置解析、clientset 构建、Informer 缓存、连通性状态与即时指标。
package k8s

import (
	"fmt"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	metricsclientset "k8s.io/metrics/pkg/client/clientset/versioned"
)

// BuildRESTConfig 使用 client-go 的标准路径合并、context 选择与集群内认证。
func BuildRESTConfig(explicit, contextName string) (*rest.Config, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = explicit
	overrides := &clientcmd.ConfigOverrides{CurrentContext: contextName}
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
	cfg, err := loader.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("读取 Kubernetes 连接配置失败，请检查 kubeconfig、context 或 Pod 的 ServiceAccount: %w", err)
	}
	return cfg, nil
}

// Clients 聚合四类客户端：核心 API、发现（探活）、metrics-server、metadata（Secret 元数据 informer）。
type Clients struct {
	Clientset  *kubernetes.Clientset
	Discovery  *discovery.DiscoveryClient
	Metrics    *metricsclientset.Clientset
	Metadata   metadata.Interface
	RESTConfig *rest.Config
}

// NewClients 基于同一 rest.Config 构建全部客户端。
func NewClients(cfg *rest.Config) (*Clients, error) {
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("构建 clientset: %w", err)
	}
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("构建 discovery client: %w", err)
	}
	mc, err := metricsclientset.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("构建 metrics clientset: %w", err)
	}
	mi, err := metadata.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("构建 metadata client: %w", err)
	}
	return &Clients{Clientset: cs, Discovery: dc, Metrics: mc, Metadata: mi, RESTConfig: cfg}, nil
}
