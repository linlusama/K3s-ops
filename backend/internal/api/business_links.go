package api

import (
	"k8s.io/apimachinery/pkg/labels"
	"sort"
)

// Match Service selectors against workload pod templates, not similar names.
// Empty selectors must not match every workload in a namespace.
func (s *Server) serviceWorkloads(namespace string, selector map[string]string) []string {
	out := []string{}
	if len(selector) == 0 {
		return out
	}
	match := labels.SelectorFromSet(selector)
	deployments, _ := s.cache.Deployments.Deployments(namespace).List(labels.Everything())
	for _, d := range deployments {
		if match.Matches(labels.Set(d.Spec.Template.Labels)) {
			out = append(out, "deployment/"+d.Name)
		}
	}
	statefulsets, _ := s.cache.StatefulSets.StatefulSets(namespace).List(labels.Everything())
	for _, d := range statefulsets {
		if match.Matches(labels.Set(d.Spec.Template.Labels)) {
			out = append(out, "statefulset/"+d.Name)
		}
	}
	sort.Strings(out)
	return out
}
