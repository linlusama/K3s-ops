package api

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

const schedulingPath = "/namespaces/test-b/workloads/deployment/cyan-new-api/"

func createSchedulingNode(t *testing.T, client *fake.Clientset, node *corev1.Node) {
	t.Helper()
	node.UID = types.UID(node.Name + "-uid")
	if node.Labels == nil {
		node.Labels = map[string]string{}
	}
	if node.Labels[corev1.LabelHostname] == "" {
		node.Labels[corev1.LabelHostname] = node.Name
	}
	node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	node.Status.Allocatable = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("8"), corev1.ResourceMemory: resource.MustParse("8Gi")}
	if _, err := client.CoreV1().Nodes().Create(context.Background(), node, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func schedulingAPIResponse[T any](t *testing.T, s *Server, token, method, route, body string) T {
	t.Helper()
	response := scopeCall(t, s.Router(), token, method, schedulingPath+route, body, 200)
	var envelope struct{ Data T }
	if err := json.Unmarshal([]byte(response), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func TestSchedulingRejectsBlockedNodesVolumesAndReadonlyRoles(t *testing.T) {
	ctx := context.Background()
	s, token, client := environmentFixture(t)
	createSchedulingNode(t, client, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a"}})
	createSchedulingNode(t, client, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-b"}})
	createSchedulingNode(t, client, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-c"}, Spec: corev1.NodeSpec{Unschedulable: true}})
	createSchedulingNode(t, client, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cp", Labels: map[string]string{"node-role.kubernetes.io/control-plane": ""}}})
	_, err := client.CoreV1().PersistentVolumes().Create(ctx, &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "local-pv"},
		Spec: corev1.PersistentVolumeSpec{NodeAffinity: &corev1.VolumeNodeAffinity{
			Required: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
				MatchExpressions: []corev1.NodeSelectorRequirement{{Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpIn, Values: []string{"worker-a"}}},
			}}},
		}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	claim, _ := client.CoreV1().PersistentVolumeClaims("test-b").Get(ctx, "keep-data", metav1.GetOptions{})
	claim.Spec.VolumeName, claim.Status.Phase = "local-pv", corev1.ClaimBound
	client.CoreV1().PersistentVolumeClaims("test-b").Update(ctx, claim, metav1.UpdateOptions{})
	deploy, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	deploy.Spec.Template.Spec.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}}
	client.AppsV1().Deployments("test-b").Update(ctx, deploy, metav1.UpdateOptions{})
	state := schedulingAPIResponse[workloadScheduling](t, s, token, "GET", "scheduling", "")
	if !state.Editable || len(state.Nodes) != 3 || state.Nodes[0].Reason != "" ||
		!strings.Contains(state.Nodes[1].Reason, "数据卷") || !strings.Contains(state.Nodes[2].Reason, "封锁") {
		t.Fatalf("unexpected node eligibility: %+v", state)
	}
	target := "worker-b"
	input := schedulingInput{TargetNode: &target, Revision: state.Revision, Reason: "切换工作节点", RequestID: "scheduling-test-123"}
	scopeCall(t, s.Router(), token, "POST", schedulingPath+"scheduling-plans", environmentJSON(input), 409)
	volumeNode := "worker-a"
	prefer := schedulingInput{TargetNode: &volumeNode, Fallback: true, Revision: state.Revision, Reason: "启用节点回退", RequestID: "scheduling-volume-test"}
	scopeCall(t, s.Router(), token, "POST", schedulingPath+"scheduling-plans", environmentJSON(prefer), 409)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只读", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}, false); err != nil {
		t.Fatal(err)
	}
	reader, _, _ := s.auth.Login("limited", "Test-password-123")
	limited := schedulingAPIResponse[workloadScheduling](t, s, reader, "GET", "scheduling", "")
	if limited.Editable || len(limited.Nodes) != 0 {
		t.Fatal("readonly role received scheduling options")
	}
	scopeCall(t, s.Router(), reader, "POST", schedulingPath+"scheduling-plans", environmentJSON(input), 403)
}

func TestSchedulingUpdatesLiveAndManagedPlacementWithFallback(t *testing.T) {
	ctx := context.Background()
	s, token, client := environmentFixture(t)
	upstreamServer, _, upstream, _ := configurationFixture(t, false)
	s.jenkins = upstreamServer.jenkins
	spec := newApplicationSpec()
	entry := upstreamServer.cat.Lookup(spec.Namespace, spec.Kind, spec.Name)
	if err := s.cat.Upsert(catalog.Entry{Namespace: spec.Namespace, Kind: spec.Kind, Name: spec.Name, BusinessGroup: spec.Business, JenkinsJob: entry.JenkinsJob}); err != nil {
		t.Fatal(err)
	}
	createSchedulingNode(t, client, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-normal"}})
	createSchedulingNode(t, client, &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-standby", Labels: map[string]string{corev1.LabelHostname: "standby-host"}},
		Spec: corev1.NodeSpec{Taints: []corev1.Taint{
			{Key: appdeploy.WorkloadStandbyTaint, Value: "true", Effect: corev1.TaintEffectNoSchedule},
			{Key: appdeploy.WorkloadStandbyTaint, Value: "true", Effect: corev1.TaintEffectNoExecute},
		}},
	})
	before, _ := client.AppsV1().Deployments("test-b").Get(ctx, spec.Name, metav1.GetOptions{})
	oldPort := before.Spec.Template.Spec.Containers[0]
	required := &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
		MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key: "node-role.kubernetes.io/control-plane", Operator: corev1.NodeSelectorOpDoesNotExist,
		}},
	}}}
	before.Spec.Template.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: required}}
	client.AppsV1().Deployments("test-b").Update(ctx, before, metav1.UpdateOptions{})
	for _, pair := range []struct {
		node, host, podNode, id string
		fallback                bool
	}{
		{"worker-standby", "standby-host", "worker-standby", "schedule-to-standby-123", false},
		{"worker-standby", "standby-host", "worker-normal", "schedule-with-fallback-123", true},
		{"", "", "worker-normal", "schedule-to-automatic-123", false},
	} {
		state := schedulingAPIResponse[workloadScheduling](t, s, token, "GET", "scheduling", "")
		if !state.Editable || !state.Managed {
			t.Fatal("managed scheduling unavailable", state.Reason)
		}
		input := schedulingInput{TargetNode: &pair.node, Fallback: pair.fallback, Revision: state.Revision, Reason: "设置调度规则", RequestID: pair.id}
		plan := schedulingAPIResponse[environmentPlan](t, s, token, "POST", "scheduling-plans", environmentJSON(input))
		input.Fingerprint = plan.Fingerprint
		pod, _ := client.CoreV1().Pods("test-b").Get(ctx, spec.Name+"-old", metav1.GetOptions{})
		pod.Spec.NodeName = pair.podNode
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		client.CoreV1().Pods("test-b").Update(ctx, pod, metav1.UpdateOptions{})
		accepted := schedulingAPIResponse[map[string]string](t, s, token, "POST", "scheduling-changes", environmentJSON(input))
		if accepted["jobId"] != pair.id {
			t.Fatal(accepted)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			task, _ := s.jobs.Get(pair.id)
			if task.State.Terminal() {
				if task.State != jobstore.StateSucceeded {
					t.Fatalf("scheduling failed: %+v", task)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("scheduling did not finish: %+v", task)
			}
			time.Sleep(10 * time.Millisecond)
		}
		after, _ := client.AppsV1().Deployments("test-b").Get(ctx, spec.Name, metav1.GetOptions{})
		wantTolerations := 0
		wantPin := pair.host
		desiredPreference := ""
		if pair.fallback {
			desiredPreference, wantPin = wantPin, ""
		} else if wantPin != "" {
			wantTolerations = 2
		}
		p := after.Spec.Template.Spec
		if p.NodeSelector[corev1.LabelHostname] != wantPin || len(p.Tolerations) != wantTolerations ||
			!reflect.DeepEqual(p.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution, required) ||
			!reflect.DeepEqual(oldPort, p.Containers[0]) || p.NodeName != "" ||
			after.Spec.Template.Annotations[appdeploy.PreferredHostnameAnnotation] != desiredPreference {
			t.Fatal("wrong live placement or unrelated container mutation")
		}
		got := schedulingAPIResponse[workloadScheduling](t, s, token, "GET", "scheduling", "")
		if got.TargetNode != pair.node || got.Fallback != pair.fallback {
			t.Fatal("wrong current placement returned", got.TargetNode, got.Fallback)
		}
		upstream.mu.Lock()
		raw, builds := upstream.raw, upstream.builds
		upstream.mu.Unlock()
		manifest, err := appdeploy.ReadManagedManifest(raw, spec)
		if err != nil || builds != 0 {
			t.Fatal("pipeline changed unexpectedly", err, builds)
		}
		var saved struct {
			Spec struct{ Template corev1.PodTemplateSpec }
		}
		if err := json.Unmarshal(manifest, &saved); err != nil {
			t.Fatal(err)
		}
		manifestPod := saved.Spec.Template.Spec
		if manifestPod.NodeSelector[corev1.LabelHostname] != wantPin || len(manifestPod.Tolerations) != wantTolerations ||
			saved.Spec.Template.Annotations[appdeploy.PreferredHostnameAnnotation] != desiredPreference {
			t.Fatal("future builds will not use saved placement")
		}
		if pair.fallback {
			standby, _ := client.CoreV1().Nodes().Get(ctx, "worker-standby", metav1.GetOptions{})
			normal, _ := client.CoreV1().Nodes().Get(ctx, "worker-normal", metav1.GetOptions{})
			for _, pod := range []corev1.PodSpec{p, manifestPod} {
				if _, reason := schedulingConstraints(&pod, normal, false, nil); reason != "" {
					t.Fatal("ordinary worker cannot accept the fallback Pod", reason)
				}
				if _, reason := schedulingConstraints(&pod, standby, false, nil); reason == "" {
					t.Fatal("fallback Pod unexpectedly bypasses standby protection")
				}
				preference := pod.Affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution
				if len(preference) != 1 || len(preference[0].Preference.MatchExpressions) != 1 ||
					!reflect.DeepEqual(preference[0].Preference.MatchExpressions[0].Values, []string{"standby-host"}) {
					t.Fatal("preferred node is missing from the scheduler scoring rule")
				}
			}
		}
	}
}
