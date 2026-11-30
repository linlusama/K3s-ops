// k3s-ops-server 启动 Kubernetes 运维平台。
// 装配顺序：config → k8s clients → informer 缓存 → metrics 轮询 → 连通心跳 → registry/auth → HTTP。
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/alerts"
	"k3s-ops/backend/internal/api"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/config"
	"k3s-ops/backend/internal/executor"
	"k3s-ops/backend/internal/harbor"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/nacos"
	"k3s-ops/backend/internal/registry"
	"k3s-ops/backend/internal/tsdb"
)

func main() {
	cfg := config.Parse()
	if err := cfg.Validate(); err != nil {
		log.Fatalf("[fatal] 配置校验失败: %v", err)
	}

	restCfg, err := k8s.BuildRESTConfig(cfg.KubeconfigPath, cfg.KubeContext)
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	clients, err := k8s.NewClients(restCfg)
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Informer 缓存（全站数据地基）——stopCh 用进程生命周期，超时只约束初始同步等待
	secretMetadata := clients.Metadata
	if cfg.DisableSecretMetadata {
		secretMetadata = nil
	}
	cache := k8s.NewCache(clients.Clientset, secretMetadata)
	if err := cache.StartAndWait(ctx.Done(), 60*time.Second); err != nil {
		log.Fatalf("[fatal] %v", err)
	}

	// 集群版本（启动时缓存一次；探活失败时保留旧值展示）
	version := "unknown"
	if v, err := clients.Discovery.ServerVersion(); err == nil {
		version = "v" + v.Major + "." + v.Minor
		if v.GitVersion != "" {
			version = v.GitVersion
		}
	}

	// metrics 轮询 + 连通心跳
	metrics := k8s.NewMetricsPoller(ctx, clients.Metrics, cfg.MetricsInterval)
	state := k8s.NewClusterState(ctx, clients.Discovery)

	// 环境注册 + 账号
	reg, err := registry.Load(cfg.EnvironmentsFile)
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	authStore, err := auth.LoadAccounts(cfg.AccountsFile)
	if err != nil {
		log.Fatalf("[fatal] %v（生成账号请执行: make passwd）", err)
	}
	authStore.SetTTL(cfg.SessionTTL)
	if err := authStore.EnablePersonalTokens(cfg.DataDir + "/auth/personal-tokens.json"); err != nil {
		log.Fatalf("[fatal] 个人 Token 存储不可用: %v", err)
	}
	if err := authStore.EnableSessionPersistence(cfg.DataDir + "/auth/sessions.json"); err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	defer func() {
		if err := authStore.FlushSessions(); err != nil {
			log.Printf("[auth] 会话续期写入失败: %v", err)
		}
	}()

	// 阶段2/3：任务存储 + 审计 + 台账 + 资产 + 执行器
	jobs, err := jobstore.Open(cfg.DataDir + "/jobs.jsonl")
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	defer jobs.Close()
	auditLog, err := audit.Open(cfg.DataDir + "/audit.jsonl")
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	defer auditLog.Close()
	cat, err := catalog.Load(cfg.CatalogFile)
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	assets, err := executor.NewAssetLog(cfg.DataDir + "/nodes.jsonl")
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	exec := executor.New(jobs, auditLog, cache, clients.Clientset, cat, reg, assets, restCfg.Host)

	// 阶段4a：内置 TSDB（历史曲线）+ 告警引擎
	ts, err := tsdb.Open(cfg.DataDir+"/metrics.jsonl", 7*24*time.Hour)
	if err != nil {
		log.Fatalf("[fatal] %v", err)
	}
	defer ts.Close()
	ts.NodeExporterPort = cfg.NodeExporterPort
	alertEng := alerts.New()
	go func() {
		t := time.NewTicker(cfg.SampleInterval)
		defer t.Stop()
		// 启动即采一轮，缩短空窗
		ts.Sample(cache, metrics.Snapshot())
		alertEng.Evaluate(cache, ts, auditLog)
		for range t.C {
			ts.Sample(cache, metrics.Snapshot())
			alertEng.Evaluate(cache, ts, auditLog)
		}
	}()

	gin.SetMode(gin.ReleaseMode)
	jc := jenkins.New(cfg.JenkinsURL, cfg.JenkinsUser, cfg.JenkinsToken)
	if !jc.Enabled() {
		log.Printf("[info] Jenkins 集成未启用（-jenkins-user/-jenkins-token 未配置）")
	}
	nr := nacos.NewRegistry()
	hc := harbor.New()
	srv := api.NewServer(cfg, cache, state, metrics, reg, authStore, clients.Clientset, version, restCfg.Host, jobs, exec, cat, auditLog, ts, alertEng, jc, nr, hc, clients.Metadata)
	srv.ConfigureFrontendInspection(clients.RESTConfig)
	if err := srv.StartReleases(ctx); err != nil {
		log.Fatalf("[fatal] 发布历史不可用: %v", err)
	}
	if err := srv.StartAutomation(); err != nil {
		log.Fatalf("[fatal] 自动化任务存储不可用: %v", err)
	}
	srv.StartApplicationDeployments(ctx)
	srv.StartNacosApplicationAccess(ctx)
	httpSrv := &http.Server{Addr: cfg.HTTPAddr, Handler: srv.Router(), ReadHeaderTimeout: 10 * time.Second}

	go func() {
		log.Printf("[info] 平台启动: http://%s （集群 %s %s，环境 %d 个，账号 %d 个）",
			displayAddr(cfg.HTTPAddr), cfg.ClusterID, version, len(reg.Environments), authStore.UserCount())
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("[fatal] HTTP 服务失败: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("[info] 收到退出信号，优雅关闭...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}

// displayAddr 监听地址转可点击 URL。
func displayAddr(addr string) string {
	if len(addr) > 0 && addr[0] == ':' {
		host, _ := os.Hostname()
		if host == "" {
			host = "127.0.0.1"
		}
		return host + addr
	}
	return addr
}
