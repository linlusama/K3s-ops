package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/catalog"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func oldNacosPipelineFixture(t *testing.T) (*Server, *configurationFixtureState, *nacosFixtureState, catalog.Entry) {
	t.Helper()
	s, _, jenkins, nacos := configurationFixture(t, true)
	spec := boundNacosSpec()
	target, _, err := s.deploymentNacosTarget(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := appdeploy.ReadManagedManifest(jenkins.raw, spec)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err = appdeploy.UpdateNacosManifest(manifest, spec, target)
	if err != nil {
		t.Fatal(err)
	}
	var old appsv1.Deployment
	json.Unmarshal(manifest, &old)
	env := []corev1.EnvVar{}
	for _, e := range old.Spec.Template.Spec.Containers[0].Env {
		if strings.HasPrefix(e.Name, "DUBBO_") || e.Name == "NACOS_CONFIG_NAMESPACE" {
			continue
		}
		env = append(env, e)
	}
	old.Spec.Template.Spec.Containers[0].Env = env
	old.Spec.Template.Spec.Containers[0].ReadinessProbe = nil
	manifest, _ = json.Marshal(old)
	jenkins.raw, err = appdeploy.ReplaceManagedManifest(jenkins.raw, spec, manifest)
	if err != nil {
		t.Fatal(err)
	}
	live, _ := s.clientset.AppsV1().Deployments(spec.Namespace).Get(context.Background(), spec.Name, metav1.GetOptions{})
	live.Spec.Template.Annotations = old.Spec.Template.Annotations
	_, err = s.clientset.AppsV1().Deployments(spec.Namespace).Update(context.Background(), live, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s, jenkins, nacos, catalog.Entry{Namespace: spec.Namespace, Kind: spec.Kind, Name: spec.Name, BusinessGroup: spec.Business, JenkinsJob: appdeploy.JobPath(spec)}
}
func TestManagedReleaseRefreshesOldNacosTemplateOnceWithoutBuilding(t *testing.T) {
	s, j, _, entry := oldNacosPipelineFixture(t)
	previous := j.raw
	for i := 0; i < 2; i++ {
		if err := s.prepareManagedRelease(context.Background(), entry, entry.JenkinsJob, false); err != nil {
			t.Fatal(err)
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.posts != 1 || j.builds != 0 || j.raw == previous {
		t.Fatal("Upgrade must be idempotent and not dispatch any build", j.posts, j.builds)
	}
	spec := boundNacosSpec()
	raw, err := appdeploy.ReadManagedManifest(j.raw, spec)
	if err != nil {
		t.Fatal(err)
	}
	var d appsv1.Deployment
	json.Unmarshal(raw, &d)
	found := false
	for _, v := range d.Spec.Template.Spec.Containers[0].Env {
		if v.Name == "DUBBO_CONFIG_CENTER_PASSWORD" {
			found = v.Value == "" && v.ValueFrom != nil && v.ValueFrom.SecretKeyRef.Name == "nacos-cyan"
		}
	}
	if !found || d.Spec.Template.Spec.Containers[0].ReadinessProbe == nil {
		t.Fatal("Old job still lacks controlled Dubbo credentials or readiness")
	}
}
func TestManagedReleaseNacosChecksBusinessAndCredentialsBeforeMutation(t *testing.T) {
	for _, scenario := range []string{"business", "password"} {
		t.Run(scenario, func(t *testing.T) {
			s, j, n, entry := oldNacosPipelineFixture(t)
			if scenario == "business" {
				entry.BusinessGroup = "gold"
			} else {
				n.loginDenied = true
			}
			if err := s.prepareManagedRelease(context.Background(), entry, entry.JenkinsJob, false); err == nil {
				t.Fatal("Invalid connection was accepted")
			}
			j.mu.Lock()
			defer j.mu.Unlock()
			if j.posts != 0 || j.builds != 0 {
				t.Fatal("Jenkins mutated before Nacos preflight passed")
			}
		})
	}
}

func TestManagedReleaseUpgradesLegacyMavenJobWithAndWithoutNacos(t *testing.T) {
	for _, bound := range []bool{false, true} {
		for _, buildOnly := range []bool{false, true} {
			s, _, j, n := configurationFixture(t, true)
			spec := newApplicationSpec()
			spec.Source = "git"
			spec.Image = ""
			spec.GitURL = "https://git.test/cyan/report.git"
			spec.GitBranch = "release"
			spec.BuildTemplate = "maven21"
			target := appdeploy.Target{Kubeconfig: "/kube/config", Build: &appdeploy.BuildTarget{GitCredential: "private-git", GitPrefixes: []string{"https://git.test/cyan/"}, Repository: "registry.test/cyan/report"}}
			if bound {
				binding := boundNacosSpec()
				spec.Nacos = binding.Nacos
				var err error
				target.Nacos, _, err = s.deploymentNacosTarget(context.Background(), spec)
				if err != nil {
					t.Fatal(err)
				}
			}
			plan, err := appdeploy.Render(spec, target)
			if err != nil {
				t.Fatal(err)
			}
			// Simulate an older generated job, keeping all ownership markers.
			from := strings.Index(plan.Jenkinsfile, "              # K3SOPS_JAR_ENTRYPOINT_CHECK")
			to := strings.Index(plan.Jenkinsfile, "              printf 'FROM %s")
			if from < 0 || to <= from {
				t.Fatal("missing generated Maven check")
			}
			plan.Jenkinsfile = plan.Jenkinsfile[:from] + plan.Jenkinsfile[to:]
			j.raw = appdeploy.ConfigXML(plan)
			entry := catalog.Entry{Namespace: spec.Namespace, Kind: spec.Kind, Name: spec.Name, BusinessGroup: spec.Business, JenkinsJob: plan.Job}
			if bound && buildOnly {
				// Building an image must not require a healthy live Nacos server.
				n.loginDenied = true
			}
			for i := 0; i < 2; i++ {
				if err := s.prepareManagedRelease(context.Background(), entry, entry.JenkinsJob, buildOnly); err != nil {
					t.Fatal(err)
				}
			}
			j.mu.Lock()
			if j.posts != 1 || j.builds != 0 || !strings.Contains(j.raw, "K3SOPS_JAR_ENTRYPOINT_CHECK") {
				t.Error("Maven release check not upgraded exactly once without dispatch", bound, buildOnly, j.posts, j.builds)
			}
			j.mu.Unlock()
		}
	}
}
