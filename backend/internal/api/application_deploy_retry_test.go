package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestApplicationRetryReusesOriginalPipelineAndCreatesOneTrackedTask(t *testing.T) {
	s, token, created := deploymentFixture(t)
	spec := newApplicationSpec()
	p := applicationPlan(t, s, token, spec)
	parent := "app-retry-parent-123"
	q := deploymentSubmit{Spec: spec, Fingerprint: p.Fingerprint, RequestID: parent, Publish: false}
	b, _ := json.Marshal(q)
	scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments", string(b), 200)
	waitApplicationWorker(t, s, parent)
	s.jobs.SetState(parent, jobstore.StateFailedExecute, "模拟构建缓存权限失败")
	requestID := "app-retry-request-123"
	for n := 0; n < 2; n++ {
		body := scopeCall(t, s.Router(), token, "POST", "/jobs/"+parent+"/retry", `{"requestId":"`+requestID+`"}`, 200)
		if !strings.Contains(body, requestID) {
			t.Fatal(body)
		}
		waitApplicationWorker(t, s, requestID)
	}
	j, _ := s.jobs.Get(requestID)
	if j.Params["retryOf"] != parent || j.Params["phase"] != "tracking" || j.Params["queueUrl"] == "" || j.Params["jenkinsJob"] != p.Job || *created != 1 {
		t.Fatal(j, *created)
	}
	if previous, _ := s.jobs.Get(parent); previous.State != jobstore.StateFailedExecute {
		t.Fatal("rewrote historical outcome")
	}
	s.jobs.SetState(requestID, jobstore.StateFailedExecute, "模拟停止")
	s.clientset.AppsV1().Deployments(spec.Namespace).Create(context.Background(), &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Namespace: spec.Namespace}}, metav1.CreateOptions{})
	scopeCall(t, s.Router(), token, "POST", "/jobs/"+parent+"/retry", `{"requestId":"app-retry-existing-123"}`, 409)
}
func TestMovedApplicationHistoryResolvesCurrentLocationWithoutRewritingStore(t *testing.T) {
	s, token, _ := deploymentFixture(t)
	entry := catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "cyan-api", BusinessGroup: "cyan", JenkinsJob: "COURSEAPP/TEST-B-CYAN-API-BE-K8S"}
	s.cat.Upsert(entry)
	j := &jobstore.Job{ID: "moved-app-history-123", Type: "application-create", Actor: "limited", Namespace: entry.Namespace, Target: "deployment/" + entry.Name, Params: map[string]any{"business": "cyan", "jenkinsJob": "K3S-PLATFORM/CYAN-TEST-B-cyan-api-K8S"}}
	s.jobs.Create(j)
	s.jobs.SetState(j.ID, jobstore.StateFailedExecute, "Jenkins FAILURE")
	body := scopeCall(t, s.Router(), token, "GET", "/jobs/"+j.ID, "", 200)
	if !strings.Contains(body, entry.JenkinsJob) || !strings.Contains(body, "originalJenkinsJob") {
		t.Fatal(body)
	}
	original, _ := s.jobs.Get(j.ID)
	if original.Params["jenkinsJob"] == entry.JenkinsJob || original.State != jobstore.StateFailedExecute {
		t.Fatal("history was overwritten")
	}
}
func TestApplicationPipelineUsesTestBExistingFolderAndSemanticName(t *testing.T) {
	s, _, _ := deploymentFixture(t)
	s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "groupcenter-org-fe", BusinessGroup: "common", JenkinsJob: "GroupAccount/TEST-B-GROUP-CENTER-ORG-FE-K8S"})
	spec := appdeploy.Spec{Business: "common", Namespace: "dev", Kind: "deployment", Name: "groupcenter-org-fe"}
	if job := s.applicationPipelinePath(spec); job != "GroupAccount/DEV-GROUP-CENTER-ORG-FE-K8S" {
		t.Fatal(job)
	}
	spec.Business = "gold"
	if job := s.applicationPipelinePath(spec); strings.HasPrefix(job, "GroupAccount/") {
		t.Fatal("followed foreign business catalog")
	}
}
