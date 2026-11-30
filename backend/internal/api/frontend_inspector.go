package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"k3s-ops/backend/internal/frontendapi"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

type frontendSourceRoute struct {
	frontendapi.Route
	Container string `json:"container"`
	Source    string `json:"source"`
	Pod       string `json:"pod,omitempty"`
}
type frontendSnapshot struct {
	Routes          []frontendSourceRoute
	ExternalScripts []string
	Warnings        []string
	CheckedAt       time.Time
	Expires         time.Time
}
type frontendInspector struct {
	mu        sync.Mutex
	cache     map[string]frontendSnapshot
	slots     chan struct{}
	readNginx func(context.Context, string, string, string) (string, error)
	readAsset func(context.Context, string, string, int32, string) (string, error)
}

func newFrontendInspector() *frontendInspector {
	return &frontendInspector{cache: map[string]frontendSnapshot{}, slots: make(chan struct{}, 2)}
}

type boundedNginxOutput struct {
	bytes.Buffer
	limit int
}

func (b *boundedNginxOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, fmt.Errorf("代理配置输出过大")
	}
	return b.Buffer.Write(p)
}

// The command, executable and arguments are fixed. No user-provided command,
// shell, file path, stdin, TTY or environment is accepted by this endpoint.
func (s *Server) ConfigureFrontendInspection(config *rest.Config) {
	assetConfig := rest.CopyConfig(config)
	version := corev1.SchemeGroupVersion
	assetConfig.GroupVersion = &version
	assetConfig.APIPath = "/api"
	assetConfig.NegotiatedSerializer = scheme.Codecs.WithoutConversion()
	assetHTTP, assetErr := rest.HTTPClientFor(assetConfig)
	var assetClient *rest.RESTClient
	if assetErr == nil {
		assetHTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		assetClient, assetErr = rest.RESTClientForConfigAndClient(assetConfig, assetHTTP)
	}
	if assetErr == nil {
		s.frontends.readAsset = func(ctx context.Context, ns, service string, port int32, path string) (string, error) {
			uri := "/api/v1/namespaces/" + ns + "/services/http:" + service + ":" + strconv.Itoa(int(port)) + "/proxy/" + strings.TrimPrefix(path, "/")
			stream, e := assetClient.Get().AbsPath(uri).Stream(ctx)
			if e != nil {
				return "", e
			}
			defer stream.Close()
			data, e := io.ReadAll(io.LimitReader(stream, 8*1024*1024+1))
			if len(data) > 8*1024*1024 {
				return string(data[:8*1024*1024]), fmt.Errorf("静态资源过大，未完整读取")
			}
			return string(data), e
		}
	}
	s.frontends.readNginx = func(ctx context.Context, namespace, pod, container string) (string, error) {
		request := s.clientset.CoreV1().RESTClient().Post().Namespace(namespace).Resource("pods").Name(pod).SubResource("exec").VersionedParams(&corev1.PodExecOptions{Container: container, Command: []string{"nginx", "-T"}, Stdout: true, Stderr: true}, scheme.ParameterCodec)
		executor, err := remotecommand.NewSPDYExecutor(config, "POST", request.URL())
		if err != nil {
			return "", err
		}
		output := &boundedNginxOutput{limit: 512 * 1024}
		err = executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: output, Stderr: io.Discard})
		if err != nil {
			return "", err
		}
		return output.String(), nil
	}
}

func (f *frontendInspector) get(key string, fresh bool) (frontendSnapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.cache[key]
	return v, ok && !fresh && time.Now().Before(v.Expires)
}
func (f *frontendInspector) put(key string, v frontendSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cache) > 200 {
		for k, x := range f.cache {
			if time.Now().After(x.Expires) {
				delete(f.cache, k)
			}
		}
	}
	v.Expires = time.Now().Add(time.Minute)
	f.cache[key] = v
}
