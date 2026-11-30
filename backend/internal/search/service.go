package search

import (
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/k8s"
)

func NormalizeQuery(value string) string {
	return strings.Join(strings.Fields(strings.ToLower(norm.NFKC.String(value))), " ")
}

func terms(q string) []string {
	var out []string
	for _, term := range strings.Fields(NormalizeQuery(q)) {
		// Pasted web/client URLs identify the endpoint; the path does not
		// describe a Kubernetes Service. Never make a network request here.
		if strings.Contains(term, "://") {
			if u, err := url.Parse(term); err == nil && u.Host != "" {
				term = u.Host
			}
		}
		out = append(out, strings.TrimSuffix(term, "/"))
	}
	return out
}

func matches(q string, fields ...string) bool {
	haystack := NormalizeQuery(strings.Join(fields, " "))
	for _, term := range terms(q) {
		if !strings.Contains(haystack, term) {
			return false
		}
	}
	return true
}

// NodeAddresses are used only to recognize access URLs of permitted Services.
// They do not add nodes or other resources to a scoped search response.
func NodeAddresses(cache *k8s.Cache) []string {
	if cache.Nodes == nil {
		return nil
	}
	nodes, _ := cache.Nodes.List(labels.Everything())
	seen := map[string]bool{}
	for _, node := range nodes {
		for _, address := range node.Status.Addresses {
			if address.Address != "" {
				seen[strings.ToLower(address.Address)] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for host := range seen {
		out = append(out, host)
	}
	sort.Strings(out)
	return out
}

func searchServices(cache *k8s.Cache, q string, nodes []string) []Result {
	svcs, _ := cache.Services.List(labels.Everything())
	type hit struct {
		result Result
		score  int
	}
	var found []hit
	portQuery := false
	for _, term := range terms(q) {
		_, _, endpoint := endpointTerm(term)
		_, err := strconv.Atoi(term)
		portQuery = portQuery || endpoint || err == nil
	}
	for _, svc := range svcs {
		score, ok := serviceMatch(svc, q, nodes)
		if !ok {
			continue
		}
		target := "/network?" + url.Values{"ns": {svc.Namespace}, "service": {svc.Name}}.Encode()
		result := Result{Kind: "service", Namespace: svc.Namespace, Name: svc.Name, Subtitle: serviceSubtitle(svc, q), Target: target}
		if portQuery {
			result.priority = score
		}
		found = append(found, hit{result, score})
	}
	// Rank before limiting, so a numeric substring in another name cannot
	// displace an exact NodePort match. Informer iteration order is unstable.
	sort.Slice(found, func(i, j int) bool {
		if found[i].score != found[j].score {
			return found[i].score > found[j].score
		}
		a, b := found[i].result, found[j].result
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Namespace < b.Namespace
	})
	out := make([]Result, 0, min(limit, len(found)))
	for _, h := range found[:min(limit, len(found))] {
		out = append(out, h.result)
	}
	return out
}

func serviceHosts(s *corev1.Service) []string {
	name, ns := s.Name, s.Namespace
	hosts := []string{name, name + "." + ns, name + "." + ns + ".svc", name + "." + ns + ".svc.cluster.local", s.Spec.ExternalName}
	for _, ip := range append(append([]string{}, s.Spec.ClusterIPs...), s.Spec.ClusterIP) {
		if ip != "" && ip != corev1.ClusterIPNone {
			hosts = append(hosts, ip)
		}
	}
	hosts = append(hosts, s.Spec.ExternalIPs...)
	for _, endpoint := range s.Status.LoadBalancer.Ingress {
		hosts = append(hosts, endpoint.IP, endpoint.Hostname)
	}
	return hosts
}

func endpointTerm(term string) (host string, port int, ok bool) {
	// Accept :30888, IPv4:port, [IPv6]:port and pasted URL hosts.
	host, value, err := net.SplitHostPort(strings.SplitN(term, "/", 2)[0])
	if err != nil {
		return "", 0, false
	}
	port, err = strconv.Atoi(value)
	return strings.TrimSuffix(host, "."), port, err == nil && port > 0 && port <= 65535
}

func hasHost(hosts []string, host string) bool {
	for _, candidate := range hosts {
		if strings.EqualFold(strings.TrimSuffix(candidate, "."), host) {
			return true
		}
	}
	return false
}

func portScore(p corev1.ServicePort, port int) int {
	if p.NodePort != 0 && int(p.NodePort) == port {
		return 1000
	}
	if int(p.Port) == port {
		return 300
	}
	if p.TargetPort.IntVal != 0 && int(p.TargetPort.IntVal) == port {
		return 200
	}
	return 0
}

func portText(p corev1.ServicePort) string {
	protocol := p.Protocol
	if protocol == "" {
		protocol = corev1.ProtocolTCP
	}
	value := strconv.Itoa(int(p.Port))
	if p.NodePort != 0 {
		value = fmt.Sprintf("NodePort %d → Service %d", p.NodePort, p.Port)
	} else {
		value = "Service " + value
	}
	if target := p.TargetPort.String(); target != "0" && target != strconv.Itoa(int(p.Port)) {
		value += " → " + target
	}
	if p.Name != "" {
		value = p.Name + " " + value
	}
	return value + "/" + string(protocol)
}

func serviceMatch(s *corev1.Service, q string, nodes []string) (int, bool) {
	hosts := serviceHosts(s)
	fields := append([]string{s.Name, s.Namespace, string(s.Spec.Type), s.Annotations["k3s-ops.io/migration-alias"]}, hosts...)
	for _, p := range s.Spec.Ports {
		fields = append(fields, portText(p))
	}
	haystack := NormalizeQuery(strings.Join(fields, " "))
	score := 0
	for _, term := range terms(q) {
		if host, port, endpoint := endpointTerm(term); endpoint {
			best := 0
			for _, p := range s.Spec.Ports {
				if host == "" {
					best = max(best, portScore(p, port))
				} else if int(p.NodePort) == port && p.NodePort != 0 && hasHost(nodes, host) || int(p.Port) == port && hasHost(hosts, host) {
					best = max(best, 1000)
				}
			}
			if best == 0 {
				return 0, false
			}
			score += best
			continue
		}
		if !strings.Contains(haystack, term) {
			return 0, false
		}
		if term == s.Name {
			score += 500
		} else if strings.HasPrefix(s.Name, term) {
			score += 100
		}
		if port, err := strconv.Atoi(term); err == nil {
			best := 0
			for _, p := range s.Spec.Ports {
				best = max(best, portScore(p, port))
			}
			score += best
		}
	}
	return score, true
}

func serviceSubtitle(s *corev1.Service, q string) string {
	ports := append([]corev1.ServicePort{}, s.Spec.Ports...)
	score := func(p corev1.ServicePort) int {
		best := 0
		for _, term := range terms(q) {
			_, value, endpoint := endpointTerm(term)
			if !endpoint {
				value, _ = strconv.Atoi(term)
			}
			best = max(best, portScore(p, value))
		}
		return best
	}
	sort.SliceStable(ports, func(i, j int) bool { return score(ports[i]) > score(ports[j]) })
	parts := []string{string(s.Spec.Type)}
	for _, port := range ports {
		parts = append(parts, portText(port))
	}
	if s.Spec.ClusterIP != "" {
		parts = append(parts, "Cluster IP "+s.Spec.ClusterIP)
	}
	if s.Spec.ExternalName != "" {
		parts = append(parts, s.Spec.ExternalName)
	}
	return strings.Join(parts, " · ")
}
