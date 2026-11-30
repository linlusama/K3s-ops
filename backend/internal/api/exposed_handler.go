package api

import (
	"fmt"
	"k3s-ops/backend/internal/appdeploy"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/k8s"
)

// ---------- 对外暴露访问地址（P10）：从 Service 实时推导，不硬编码文档 ----------

// exposedRow 对外地址行。
type exposedRow struct {
	AliasFor    string   `json:"aliasFor,omitempty"`
	Workloads   []string `json:"workloads"`
	Name        string   `json:"name"`
	Namespace   string   `json:"namespace"`
	Group       string   `json:"group"`     // frontend | middleware | backend | platform
	Addresses   []string `json:"addresses"` // http://node.example.com:30505
	ServicePort int32    `json:"servicePort"`
	NodePort    int32    `json:"nodePort"`
	ClusterDNS  string   `json:"clusterDNS"` // svc.cluster.local:port
	Note        string   `json:"note,omitempty"`
	AccessType  string   `json:"accessType,omitempty"`
	Protocol    string   `json:"protocol,omitempty"` // Declared protocol for managed application mappings.
}

// 中间件名单（按服务名前缀/包含匹配）
var middlewareNames = []string{"mysql", "redis", "nacos", "xxl-job", "xxljob", "elasticsearch", "mq", "rocketmq", "rabbitmq", "kafka", "zookeeper", "minio"}

func svcGroup(name string) string {
	l := strings.ToLower(name)
	for _, m := range middlewareNames {
		if strings.Contains(l, m) {
			return "middleware"
		}
	}
	if strings.Contains(l, "-fe-") || strings.HasSuffix(l, "-fe") || strings.Contains(l, "frontend") || strings.Contains(l, "fe-web") {
		return "frontend"
	}
	return "backend"
}

var mwNotes = map[string]string{
	"mysql":         "按 schema 分账号授权；管理入口见受限凭据文档",
	"redis":         "直连模式；集群内应用走 Sentinel 发现（redis-test-b-sentinel:26379，主节点名 test-b-master）",
	"nacos":         "控制台地址 = 同地址 /nacos；example-team 实例另有 gRPC 端口 31849",
	"elasticsearch": "需 elastic 账号认证；匿名访问 401",
}

// handleExposedEndpoints GET /clusters/{cid}/exposed-endpoints?ns=test-b
// 从 Service 缓存列出全部 NodePort 暴露：前端入口 / 中间件直连 / 后端 API。
func (s *Server) handleExposedEndpoints(c *gin.Context) {
	s = s.forRequest(c)
	nsFilter := c.DefaultQuery("ns", "test-b")

	entryIP := s.nodePortEntryIP()

	svcs, _ := s.cache.Services.Services(nsFilter).List(labels.Everything())
	rows := []exposedRow{}
	for _, svc := range svcs {
		if svc.Spec.Type != corev1.ServiceTypeNodePort {
			continue
		}
		workloads := s.serviceWorkloads(svc.Namespace, svc.Spec.Selector)
		group := s.exposedServiceGroup(svc, workloads)
		_, mapped := mappedServicePort(svc)
		for _, p := range svc.Spec.Ports {
			if p.NodePort == 0 || entryIP == "" {
				continue
			}
			row := exposedRow{
				AccessType:  "nodeport",
				AliasFor:    svc.Annotations["k3s-ops.io/migration-alias"],
				Workloads:   workloads,
				Name:        svc.Name,
				Namespace:   svc.Namespace,
				Group:       group,
				Addresses:   []string{"http://" + net.JoinHostPort(entryIP, strconv.Itoa(int(p.NodePort)))},
				ServicePort: p.Port,
				NodePort:    p.NodePort,
				ClusterDNS:  svc.Name + "." + svc.Namespace + ".svc.cluster.local:" + strconv.Itoa(int(p.Port)),
			}
			if mapped {
				row.Protocol = strings.ToUpper(p.Name)
				row.Addresses = []string{nodePortAddress(entryIP, p.NodePort, p.Name)}
			}
			if group == "middleware" {
				for key, note := range mwNotes {
					if strings.Contains(strings.ToLower(svc.Name), key) {
						row.Note = note
						break
					}
				}
			}
			rows = append(rows, row)
		}
	}

	if s.cache.Ingresses != nil {
		ings, _ := s.cache.Ingresses.Ingresses(nsFilter).List(labels.Everything())
		for _, ing := range ings {
			for _, r := range ing.Spec.Rules {
				if r.HTTP == nil || r.Host == "" || strings.Contains(r.Host, "*") {
					continue
				}
				tls := false
				for _, v := range ing.Spec.TLS {
					for _, host := range v.Hosts {
						tls = tls || host == r.Host
					}
				}
				for _, p := range r.HTTP.Paths {
					if p.Backend.Service == nil {
						continue
					}
					backend := p.Backend.Service
					svc, err := s.cache.Services.Services(ing.Namespace).Get(backend.Name)
					if err != nil {
						continue
					}
					port := backend.Port.Number
					if port == 0 {
						for _, v := range svc.Spec.Ports {
							if v.Name == backend.Port.Name {
								port = v.Port
							}
						}
					}
					path := p.Path
					if path == "" {
						path = "/"
					}
					workloads := s.serviceWorkloads(svc.Namespace, svc.Spec.Selector)
					rows = append(rows, exposedRow{AliasFor: svc.Annotations["k3s-ops.io/migration-alias"], Workloads: workloads, Name: svc.Name, Namespace: svc.Namespace, Group: s.exposedServiceGroup(svc, workloads), Addresses: []string{appdeploy.IngressURL(r.Host, path, tls)}, ServicePort: port, ClusterDNS: fmt.Sprintf("%s.%s.svc.cluster.local:%d", svc.Name, svc.Namespace, port), Note: "Ingress " + ing.Name + "；访问域名需要 DNS 或 hosts 解析到控制器入口，地址存在不代表服务可用", AccessType: "ingress"})
				}
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		// 组序：前端 < 中间件 < 后端 < 平台；组内按名称
		order := map[string]int{"frontend": 0, "middleware": 1, "backend": 2, "platform": 3}
		if order[rows[i].Group] != order[rows[j].Group] {
			return order[rows[i].Group] < order[rows[j].Group]
		}
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return strings.Join(rows[i].Addresses, "") < strings.Join(rows[j].Addresses, "")
	})
	if s.scope != nil && len(rows) == 0 {
		entryIP = ""
	}
	s.OK(c, gin.H{"entryIP": entryIP, "namespace": nsFilter, "items": rows})
}

func nodePortIP(nodes []*corev1.Node) string {
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	entryIP := ""
	for _, n := range nodes {
		if k8s.NodeReady(n) && !n.Spec.Unschedulable {
			_, cp := n.Labels["node-role.kubernetes.io/control-plane"]
			if !cp {
				entryIP = internalIP(n)
				break
			}
		}
	}
	if entryIP == "" { // 退化：任一 Ready 节点
		for _, n := range nodes {
			if k8s.NodeReady(n) {
				entryIP = internalIP(n)
				break
			}
		}
	}

	return entryIP
}
