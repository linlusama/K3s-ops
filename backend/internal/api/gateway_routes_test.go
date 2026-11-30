package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strconv"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	netlisters "k8s.io/client-go/listers/networking/v1"
	ktesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

func gatewayFixture(t *testing.T) (*Server, string, string) {
	t.Helper()
	s, token, _ := deploymentFixture(t)
	ctx := context.Background()
	admin, _, _ := s.auth.Login("admin", "Test-password-123")
	client := s.clientset.(*fake.Clientset)
	client.PrependReactor("create", "selfsubjectaccessreviews", func(a ktesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.SelfSubjectAccessReview{Status: authv1.SubjectAccessReviewStatus{Allowed: true}}, nil
	})
	deps, _ := s.cache.Deployments.Deployments("test-b").List(labels.Everything())
	for _, d := range deps {
		client.AppsV1().Deployments("test-b").Create(ctx, d.DeepCopy(), metav1.CreateOptions{})
	}
	for _, name := range []string{"cyan-api", "gold-api"} {
		client.CoreV1().Services("test-b").Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test-b", UID: types.UID(name), ResourceVersion: "1"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": name}, ClusterIP: "10.0.0.10", Ports: []corev1.ServicePort{{Name: "http", Port: 8080, Protocol: corev1.ProtocolTCP}}}}, metav1.CreateOptions{})
	}
	client.NetworkingV1().IngressClasses().Create(ctx, &netv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik", UID: "class-uid", ResourceVersion: "1"}}, metav1.CreateOptions{})
	// The client-go tracker doesn't implement dry-run or optimistic concurrency.
	client.PrependReactor("*", "ingresses", func(a ktesting.Action) (bool, runtime.Object, error) {
		resource := schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}
		switch v := a.(type) {
		case ktesting.CreateActionImpl:
			i := v.GetObject().(*netv1.Ingress)
			if len(v.GetCreateOptions().DryRun) > 0 {
				return true, i.DeepCopy(), nil
			}
			i.UID = types.UID("uid-" + i.Name)
			i.ResourceVersion = "1"
		case ktesting.UpdateActionImpl:
			i := v.GetObject().(*netv1.Ingress)
			old, e := client.Tracker().Get(netv1.SchemeGroupVersion.WithResource("ingresses"), a.GetNamespace(), i.Name)
			if e != nil {
				return true, nil, e
			}
			if i.ResourceVersion != old.(*netv1.Ingress).ResourceVersion {
				return true, nil, apierrors.NewConflict(resource, i.Name, nil)
			}
			if len(v.GetUpdateOptions().DryRun) > 0 {
				return true, i.DeepCopy(), nil
			}
			n, _ := strconv.Atoi(i.ResourceVersion)
			i.ResourceVersion = strconv.Itoa(n + 1)
		case ktesting.DeleteActionImpl:
			old, e := client.Tracker().Get(netv1.SchemeGroupVersion.WithResource("ingresses"), a.GetNamespace(), v.Name)
			if e != nil {
				return true, nil, e
			}
			pre := v.GetDeleteOptions().Preconditions
			if pre != nil && (pre.UID != nil && *pre.UID != old.(*netv1.Ingress).UID || pre.ResourceVersion != nil && *pre.ResourceVersion != old.(*netv1.Ingress).ResourceVersion) {
				return true, nil, apierrors.NewConflict(resource, v.Name, nil)
			}
			if len(v.GetDeleteOptions().DryRun) > 0 {
				return true, nil, nil
			}
		}
		return false, nil, nil
	})
	return s, token, admin
}
func gatewayNewRequest() gatewayRequest {
	return gatewayRequest{Action: "create", Spec: gatewaySpec{Name: "cyan-gateway", Business: "cyan", Class: "traefik", Host: "api.dev.example.com", Paths: []gatewayPath{{Path: "/", PathType: "Prefix", Service: "cyan-api", Port: "8080"}}, Reason: "配置课程开发环境入口"}}
}
func gatewayPreview(t *testing.T, s *Server, token string, r gatewayRequest) gatewayPlan {
	t.Helper()
	b, _ := json.Marshal(r)
	body := scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 200)
	var out struct{ Data gatewayPlan }
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out.Data
}
func gatewaySubmit(t *testing.T, s *Server, token string, r gatewayRequest, p gatewayPlan, id string, want int) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"action": r.Action, "spec": r.Spec, "fingerprint": p.Fingerprint, "requestId": id})
	return scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-changes", string(b), want)
}
func TestGatewayRoutePreviewCreateUpdateDeleteAndIdempotency(t *testing.T) {
	s, token, _ := gatewayFixture(t)
	r := gatewayNewRequest()
	p := gatewayPreview(t, s, token, r)
	api := s.clientset.NetworkingV1().Ingresses("test-b")
	ctx := context.Background()
	if _, e := api.Get(ctx, r.Spec.Name, metav1.GetOptions{}); !apierrors.IsNotFound(e) {
		t.Fatal("preview created live ingress")
	}
	id := "gateway-create-request-1"
	gatewaySubmit(t, s, token, r, p, id, 200)
	gatewaySubmit(t, s, token, r, p, id, 200)
	j, _ := s.jobs.Get("ingress-" + id)
	if j.State != jobstore.StateSucceeded {
		t.Fatalf("%+v", j)
	}
	items, _ := api.List(ctx, metav1.ListOptions{})
	if len(items.Items) != 1 {
		t.Fatal("duplicate route")
	}
	old := &items.Items[0]
	old.Annotations["preserved.example.org/annotation"] = "keep"
	old, err := api.Update(ctx, old, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.Action = "update"
	r.Spec.UID = string(old.UID)
	r.Spec.Version = old.ResourceVersion
	r.Spec.Host = "new.dev.example.com"
	p = gatewayPreview(t, s, token, r)
	gatewaySubmit(t, s, token, r, p, "gateway-update-request-1", 200)
	updated, _ := api.Get(ctx, r.Spec.Name, metav1.GetOptions{})
	if updated.Spec.Rules[0].Host != r.Spec.Host || updated.Annotations["preserved.example.org/annotation"] != "keep" {
		t.Fatal(updated)
	}
	stale := r
	stale.Spec.Host = "stale.dev.example.com"
	b, _ := json.Marshal(stale)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 409)
	r.Action = "delete"
	r.Spec.Version = updated.ResourceVersion
	p = gatewayPreview(t, s, token, r)
	if _, e := api.Get(ctx, r.Spec.Name, metav1.GetOptions{}); e != nil {
		t.Fatal("delete preview removed ingress")
	}
	gatewaySubmit(t, s, token, r, p, "gateway-delete-request-1", 200)
	if _, e := api.Get(ctx, r.Spec.Name, metav1.GetOptions{}); !apierrors.IsNotFound(e) {
		t.Fatal("delete failed")
	}
	if _, e := s.clientset.CoreV1().Services("test-b").Get(ctx, "cyan-api", metav1.GetOptions{}); e != nil {
		t.Fatal("deleted service")
	}
	if len(s.jobs.List(100)) != 3 {
		t.Fatal("idempotent submission created another job")
	}
	scopeCall(t, s.Router(), token, "GET", "/jobs/ingress-"+id, "", 200)
}
func TestGatewayScopeForeignBackendConflictsAndFingerprint(t *testing.T) {
	s, token, admin := gatewayFixture(t)
	r := gatewayNewRequest()
	p := gatewayPreview(t, s, token, r)
	changed := r
	changed.Spec.Paths = append([]gatewayPath{}, r.Spec.Paths...)
	changed.Spec.Paths[0].Service = "gold-api"
	b, _ := json.Marshal(changed)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 403)
	changed = r
	changed.Spec.Business = "gold"
	b, _ = json.Marshal(changed)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 403)
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-a/gateway-routes", "", 403)
	body := scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/gateway-routes", "", 200)
	if strings.Contains(body, "gold-api") {
		t.Fatal("foreign service leaked")
	}
	ctx := context.Background()
	svc, _ := s.clientset.CoreV1().Services("test-b").Get(ctx, "cyan-api", metav1.GetOptions{})
	svc.ResourceVersion = "new-version"
	s.clientset.CoreV1().Services("test-b").Update(ctx, svc, metav1.UpdateOptions{})
	gatewaySubmit(t, s, token, r, p, "gateway-stale-service-1", 409)
	if len(s.jobs.List(100)) != 0 {
		t.Fatal("stale preview created task")
	}
	// An unseen foreign workload matching the selector must still be rejected.
	s.clientset.AppsV1().Deployments("test-b").Create(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "gold-api-hidden", Namespace: "test-b"}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "cyan-api"}}}}}, metav1.CreateOptions{})
	b, _ = json.Marshal(r)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 403)
	s.clientset.AppsV1().Deployments("test-b").Delete(ctx, "gold-api-hidden", metav1.DeleteOptions{})
	pt := netv1.PathTypePrefix
	class := "traefik"
	foreign := &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "private-foreign-route", Namespace: "test-a"}, Spec: netv1.IngressSpec{IngressClassName: &class, Rules: []netv1.IngressRule{{Host: "*.dev.example.com", IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{{Path: "/", PathType: &pt, Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: "private-backend", Port: netv1.ServiceBackendPort{Number: 80}}}}}}}}}}}
	s.clientset.NetworkingV1().Ingresses("test-a").Create(ctx, foreign, metav1.CreateOptions{})
	body = scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 409)
	if strings.Contains(body, "private-") || strings.Contains(body, "test-a") {
		t.Fatal("conflict reveals foreign routing")
	}
	foreign.Spec.IngressClassName = nil
	s.clientset.NetworkingV1().Ingresses("test-a").Update(ctx, foreign, metav1.UpdateOptions{})
	// Page access alone does not grant write access, even without a data scope.
	role := auth.RoleDefinition{ID: "limited", Name: "网关只读", Permissions: []string{"page.ingresses"}}
	if e := s.auth.PutRole(role, false); e != nil {
		t.Fatal(e)
	}
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/gateway-routes", "", 200)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 403)
	if !s.auth.Can("admin", "ingress.write") {
		t.Fatal("administrator cannot write")
	}
	_ = admin
}
func TestGatewayRejectsExternalOwnershipAndInvalidRoutes(t *testing.T) {
	s, token, admin := gatewayFixture(t)
	ctx := context.Background()
	r := gatewayNewRequest()
	for _, f := range []func(*gatewayRequest){func(r *gatewayRequest) { r.Spec.Host = "http://api.example.com" }, func(r *gatewayRequest) { r.Spec.Paths[0].Port = "1234" }, func(r *gatewayRequest) { r.Spec.Paths[0].Path = "/bad?query=1" }, func(r *gatewayRequest) {
		r.Spec.Paths = append(r.Spec.Paths, gatewayPath{"/api", "Prefix", "cyan-api", "8080"})
	}} {
		v := r
		v.Spec.Paths = append([]gatewayPath{}, r.Spec.Paths...)
		f(&v)
		b, _ := json.Marshal(v)
		status := 400
		if len(v.Spec.Paths) > 1 {
			status = 409
		}
		scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), status)
	}
	old := &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: r.Spec.Name, Namespace: "test-b"}, Spec: netv1.IngressSpec{}}
	s.clientset.NetworkingV1().Ingresses("test-b").Create(ctx, old, metav1.CreateOptions{})
	r.Action = "update"
	r.Spec.UID = string(old.UID)
	r.Spec.Version = old.ResourceVersion
	b, _ := json.Marshal(r)
	scopeCall(t, s.Router(), admin, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 409)
	// Default/resource backends and nil HTTP rules are valid Kubernetes shapes; list must not panic.
	scopeCall(t, s.Router(), admin, "GET", "/namespaces/test-b/gateway-routes", "", 200)
	s.reg.SetState("test", "frozen")
	r = gatewayNewRequest()
	b, _ = json.Marshal(r)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 409)
}
func TestGatewayTLSCertificateAndPrivateKeyNeverReturned(t *testing.T) {
	s, _, admin := gatewayFixture(t)
	ctx := context.Background()
	r := gatewayNewRequest()
	r.Spec.TLSSecret = "gateway-cert"
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	keyDER, _ := x509.MarshalECPrivateKey(key)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: r.Spec.Host}, DNSNames: []string{r.Spec.Host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	der, _ := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: r.Spec.TLSSecret, Namespace: "test-b", UID: "tls-uid", ResourceVersion: "1"}, Type: corev1.SecretTypeTLS, Data: map[string][]byte{"tls.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), "tls.key": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})}}
	s.clientset.CoreV1().Secrets("test-b").Create(ctx, secret, metav1.CreateOptions{})
	p := gatewayPreview(t, s, admin, r)
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "PRIVATE KEY") || strings.Contains(string(raw), string(secret.Data["tls.key"])) {
		t.Fatal("certificate private key leaked")
	}
	r.Spec.Host = "other.example.com"
	b, _ := json.Marshal(r)
	scopeCall(t, s.Router(), admin, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 409)
	r.Spec.Host = template.DNSNames[0]
	secret.ResourceVersion = "2"
	s.clientset.CoreV1().Secrets("test-b").Update(ctx, secret, metav1.UpdateOptions{})
	gatewaySubmit(t, s, admin, r, p, "gateway-changed-cert-1", 409)
}

func TestIngressTLSOwnershipAndNonHTTPListSafety(t *testing.T) {
	s, token, admin := gatewayFixture(t)
	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, name := range []string{"cyan-api", "gold-api"} {
		tlsRefs := []netv1.IngressTLS{{SecretName: "shared-cert"}}
		if name == "cyan-api" {
			tlsRefs = append(tlsRefs, netv1.IngressTLS{SecretName: "cyan-cert"})
		}
		idx.Add(&netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test-b"}, Spec: netv1.IngressSpec{TLS: tlsRefs, Rules: []netv1.IngressRule{{Host: name + ".example.com", IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{{Path: "/", Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: name}}}}}}}}}})
	}
	idx.Add(&netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "non-http", Namespace: "test-b"}, Spec: netv1.IngressSpec{Rules: []netv1.IngressRule{{Host: "none.example.com"}, {IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{{Backend: netv1.IngressBackend{Resource: &corev1.TypedLocalObjectReference{Kind: "StorageBucket", Name: "static"}}}}}}}}}})
	s.cache.Ingresses = netlisters.NewIngressLister(idx)
	q := s.newRequestScope(s.auth.Scope("limited"))
	if !q.allowed("secret", "test-b", "cyan-cert") || q.allowed("secret", "test-b", "shared-cert") {
		t.Fatal("TLS reference ownership not intersected")
	}
	scopeCall(t, s.Router(), admin, "GET", "/namespaces/test-b/ingresses", "", 200)
	body := scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/gateway-routes", "", 200)
	var out struct{ Data gatewayOptions }
	json.Unmarshal([]byte(body), &out)
	if !out.Data.Writable {
		t.Fatal("namespace permission not shown")
	}
}
