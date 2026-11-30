// Package search 全局搜索：在 Informer 本地缓存上做内存匹配，跨所有命名空间。
package search

import (
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/k8s"
)

// Result 单条搜索结果。target 供前端路由跳转。
type Result struct {
	Kind      string `json:"kind"` // pod|node|service|image|ingress|pvc|deployment|statefulset
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Subtitle  string `json:"subtitle,omitempty"`
	Target    string `json:"target,omitempty"` // 前端路由路径
	priority  int    // Exact port/endpoint matches precede incidental numeric names.
}

// Response 搜索响应（每类 ≤ limit）。
type Response struct {
	Query   string   `json:"query"`
	Results []Result `json:"results"`
	Total   int      `json:"total"`
}

const limit = 10

// Search searches the authorized cache. Optional node addresses let scoped users
// find their own NodePort URLs without granting access to the Nodes page.
func Search(cache *k8s.Cache, q string, nodeAddresses ...string) Response {
	q = NormalizeQuery(q)
	resp := Response{Query: q, Results: []Result{}}
	if q == "" {
		return resp
	}
	var results []Result

	results = append(results, searchNodes(cache, q)...)
	results = append(results, searchPods(cache, q)...)
	if len(nodeAddresses) == 0 {
		nodeAddresses = NodeAddresses(cache)
	}
	results = append(results, searchServices(cache, q, nodeAddresses)...)
	results = append(results, searchImages(cache, q)...)
	results = append(results, searchIngresses(cache, q)...)
	results = append(results, searchPVCs(cache, q)...)
	results = append(results, searchWorkloads(cache, q)...)

	if len(results) > 0 {
		resp.Results = results
	}
	resp.Total = len(results)
	return resp
}

func searchNodes(cache *k8s.Cache, q string) []Result {
	nodes, _ := cache.Nodes.List(labels.Everything())
	var out []Result
	for _, n := range nodes {
		fields := []string{n.Name}
		for _, a := range n.Status.Addresses {
			fields = append(fields, a.Address)
		}
		if !matches(q, fields...) {
			continue
		}
		ip := ""
		for _, a := range n.Status.Addresses {
			if a.Type == "InternalIP" {
				ip = a.Address
			}
		}
		out = append(out, Result{Kind: "node", Name: n.Name, Subtitle: ip, Target: "/nodes?name=" + n.Name})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func searchPods(cache *k8s.Cache, q string) []Result {
	pods := cache.AllPods()
	var out []Result
	for _, p := range pods {
		if !matches(q, p.Name, p.Namespace, p.Status.PodIP, p.Spec.NodeName) {
			continue
		}
		sub := p.Status.PodIP
		if sub == "" {
			sub = string(p.Status.Phase)
		}
		out = append(out, Result{Kind: "pod", Namespace: p.Namespace, Name: p.Name, Subtitle: sub, Target: "/workloads?ns=" + p.Namespace + "&pod=" + p.Name})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func searchImages(cache *k8s.Cache, q string) []Result {
	pods := cache.AllPods()
	seen := map[string]bool{}
	var out []Result
	for _, p := range pods {
		for _, c := range p.Spec.Containers {
			img := c.Image
			if seen[img] || !matches(q, img, p.Namespace) {
				continue
			}
			seen[img] = true
			out = append(out, Result{Kind: "image", Namespace: p.Namespace, Name: img, Subtitle: p.Name, Target: "/workloads?ns=" + p.Namespace + "&pod=" + p.Name})
			break
		}
		if len(out) >= limit {
			break
		}
	}
	return out
}

func searchIngresses(cache *k8s.Cache, q string) []Result {
	ings, _ := cache.Ingresses.List(labels.Everything())
	var out []Result
	for _, ing := range ings {
		fields := []string{ing.Name, ing.Namespace}
		var hosts []string
		for _, r := range ing.Spec.Rules {
			hosts = append(hosts, r.Host)
			fields = append(fields, r.Host)
			if r.HTTP != nil {
				for _, path := range r.HTTP.Paths {
					fields = append(fields, r.Host+path.Path)
					if path.Backend.Service != nil {
						fields = append(fields, path.Backend.Service.Name, path.Backend.Service.Port.Name)
					}
				}
			}
		}
		if !matches(q, fields...) {
			continue
		}
		out = append(out, Result{Kind: "ingress", Namespace: ing.Namespace, Name: ing.Name, Subtitle: strings.Join(hosts, " · "), Target: "/network?ns=" + ing.Namespace})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func searchPVCs(cache *k8s.Cache, q string) []Result {
	pvcs, _ := cache.PVCs.List(labels.Everything())
	var out []Result
	for _, pvc := range pvcs {
		if !matches(q, pvc.Name, pvc.Namespace) {
			continue
		}
		out = append(out, Result{Kind: "pvc", Namespace: pvc.Namespace, Name: pvc.Name, Subtitle: string(pvc.Status.Phase), Target: "/storage?ns=" + pvc.Namespace})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func searchWorkloads(cache *k8s.Cache, q string) []Result {
	var out []Result
	deps, _ := cache.Deployments.List(labels.Everything())
	for _, d := range deps {
		if matches(q, d.Name, d.Namespace) {
			out = append(out, Result{Kind: "deployment", Namespace: d.Namespace, Name: d.Name, Subtitle: "Deployment", Target: "/workloads?ns=" + d.Namespace + "&wl=deployment/" + d.Name})
		}
		if len(out) >= limit {
			return out
		}
	}
	stss, _ := cache.StatefulSets.List(labels.Everything())
	for _, s := range stss {
		if matches(q, s.Name, s.Namespace) {
			out = append(out, Result{Kind: "statefulset", Namespace: s.Namespace, Name: s.Name, Subtitle: "StatefulSet", Target: "/workloads?ns=" + s.Namespace + "&wl=statefulset/" + s.Name})
		}
		if len(out) >= limit {
			return out
		}
	}
	return out
}

// SortResults 按类型聚簇排序（稳定输出）。
func SortResults(rs []Result) {
	order := map[string]int{"node": 0, "deployment": 1, "statefulset": 2, "pod": 3, "service": 4, "ingress": 5, "pvc": 6, "image": 7}
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].priority != rs[j].priority {
			return rs[i].priority > rs[j].priority
		}
		return order[rs[i].Kind] < order[rs[j].Kind]
	})
}
