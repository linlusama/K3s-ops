// Package config 解析平台运行配置：HTTP 监听、kubeconfig、种子/账号文件路径等。
package config

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"k3s-ops/backend/internal/pipelinelayout"
)

// AppConfig 平台静态配置（阶段2：单进程 + 受控写操作）。
type AppConfig struct {
	MCPPublicURL            string
	MCPDistDir              string
	MCPCAFile               string
	MCPTrustedLoopbackProxy bool
	MCPAllowHTTP            bool
	HTTPAddr                string // 监听地址，默认 :8080
	KubeconfigPath          string // 显式 kubeconfig；空则按 env/home/incluster 顺序解析
	KubeContext             string // 空则沿用 kubeconfig 的 current-context
	DisableSecretMetadata   bool
	EnvironmentsFile        string        // 环境注册种子 YAML
	AccountsFile            string        // 登录账号 YAML（bcrypt 哈希）
	CatalogFile             string        // 服务台账 YAML（扩缩容门禁）
	DataDir                 string        // 任务/审计 JSONL 落盘目录
	MetricsInterval         time.Duration // metrics-server 拉取间隔，默认 15s
	SampleInterval          time.Duration // TSDB 采样间隔，默认 30s
	NodeExporterPort        int           // node-exporter 端口（0=不采集磁盘水位）
	SessionTTL              time.Duration // 登录会话有效期，默认 12h（滑动续期）
	StaticDir               string        // 可选：前端静态文件目录（优先于内嵌）
	ClusterID               string
	ClusterName             string

	// 阶段4b：Jenkins 集成（§5.3）；user/token 为空=未启用
	JenkinsURL   string
	JenkinsUser  string
	JenkinsToken string

	// P8 插件（凭据走环境变量 K3SOPS_*，见各 adapter）
	PrometheusURL      string
	SkyWalkingURL      string
	SkyWalkingTimezone string
}

// Parse 从命令行 flag 读取配置；文件路径支持 K3SOPS_CONFIG_DIR 环境变量与向上查找。
func Parse() *AppConfig {
	c := &AppConfig{}
	flag.StringVar(&c.MCPPublicURL, "mcp-public-url", os.Getenv("K3SOPS_MCP_PUBLIC_URL"), "MCP 自动化服务根地址")
	flag.BoolVar(&c.MCPAllowHTTP, "mcp-allow-http", os.Getenv("K3SOPS_MCP_ALLOW_HTTP") == "true", "允许个人 Token 使用 HTTP 内网入口")
	flag.StringVar(&c.MCPDistDir, "mcp-dist-dir", os.Getenv("K3SOPS_MCP_DIST_DIR"), "MCP 安装包目录")
	flag.StringVar(&c.MCPCAFile, "mcp-ca-file", os.Getenv("K3SOPS_MCP_CA_FILE"), "MCP HTTPS 公共 CA 证书文件")
	flag.BoolVar(&c.MCPTrustedLoopbackProxy, "mcp-trust-loopback-proxy", false, "仅信任本机反向代理设置的 HTTPS 头")
	flag.StringVar(&c.HTTPAddr, "addr", envDefault("K3SOPS_ADDR", ":8080"), "HTTP 监听地址")
	flag.StringVar(&c.KubeconfigPath, "kubeconfig", os.Getenv("K3SOPS_KUBECONFIG"), "显式 kubeconfig 路径")
	flag.StringVar(&c.KubeContext, "kube-context", os.Getenv("K3SOPS_KUBE_CONTEXT"), "选择 kubeconfig 中的 context")
	flag.BoolVar(&c.DisableSecretMetadata, "disable-secret-metadata", os.Getenv("K3SOPS_DISABLE_SECRET_METADATA") == "true", "跳过集群级 Secret 元数据缓存")
	flag.StringVar(&c.EnvironmentsFile, "environments", "", "环境注册种子文件（默认自动查找 config/environments.seed.yaml）")
	flag.StringVar(&c.AccountsFile, "accounts", "", "账号文件（默认自动查找 config/accounts.yaml）")
	flag.StringVar(&c.CatalogFile, "catalog", "", "服务台账文件（默认自动查找 config/servicecatalog.yaml）")
	flag.StringVar(&c.DataDir, "data-dir", os.Getenv("K3SOPS_DATA_DIR"), "任务和审计数据目录")
	flag.DurationVar(&c.MetricsInterval, "metrics-interval", 15*time.Second, "metrics-server 拉取间隔")
	flag.DurationVar(&c.SampleInterval, "sample-interval", 30*time.Second, "历史曲线采样间隔")
	flag.IntVar(&c.NodeExporterPort, "node-exporter-port", 9100, "node-exporter 端口（0=禁用磁盘水位采集）")
	flag.DurationVar(&c.SessionTTL, "session-ttl", 12*time.Hour, "会话有效期（滑动续期）")
	flag.StringVar(&c.StaticDir, "static-dir", "", "前端静态文件目录（可选，优先于内嵌资源）")
	flag.StringVar(&c.ClusterID, "cluster-id", envDefault("K3SOPS_CLUSTER_ID", "k3s-main"), "平台内集群标识")
	flag.StringVar(&c.ClusterName, "cluster-name", envDefault("K3SOPS_CLUSTER_NAME", "Kubernetes 集群"), "平台内集群显示名")
	flag.StringVar(&c.JenkinsURL, "jenkins-url", os.Getenv("K3SOPS_JENKINS_URL"), "Jenkins 地址")
	flag.StringVar(&c.JenkinsUser, "jenkins-user", os.Getenv("K3SOPS_JENKINS_USER"), "Jenkins API 用户")
	flag.StringVar(&c.JenkinsToken, "jenkins-token", os.Getenv("K3SOPS_JENKINS_TOKEN"), "Jenkins API Token")
	flag.StringVar(&c.PrometheusURL, "prometheus-url", os.Getenv("K3SOPS_PROMETHEUS_URL"), "Prometheus 查询地址")
	flag.StringVar(&c.SkyWalkingURL, "skywalking-url", os.Getenv("K3SOPS_SKYWALKING_URL"), "SkyWalking OAP HTTP 地址")
	zone := os.Getenv("K3SOPS_SKYWALKING_TIMEZONE")
	if zone == "" {
		zone = "Asia/Shanghai"
	}
	flag.StringVar(&c.SkyWalkingTimezone, "skywalking-timezone", zone, "OAP 查询时区")
	flag.Parse()

	if c.EnvironmentsFile == "" {
		c.EnvironmentsFile = findConfigFile("environments.seed.yaml")
	}
	if c.AccountsFile == "" {
		c.AccountsFile = findConfigFile("accounts.yaml")
	}
	if c.CatalogFile == "" {
		c.CatalogFile = findConfigFile("servicecatalog.yaml")
	}
	if c.DataDir == "" {
		c.DataDir = filepath.Join(filepath.Dir(c.EnvironmentsFile), "data")
	}
	return c
}

func envDefault(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// findConfigFile 从 $K3SOPS_CONFIG_DIR、./config、../config、../../config 依次查找。
func findConfigFile(name string) string {
	if dir := os.Getenv("K3SOPS_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, name)
	}
	cwd, _ := os.Getwd()
	candidates := []string{
		filepath.Join(cwd, "config", name),
		filepath.Join(cwd, "..", "config", name),
		filepath.Join(cwd, "..", "..", "config", name),
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return candidates[0] // 找不到也返回首选路径，由调用方给出清晰报错
}

// Validate 启动前校验，返回用户可读的错误。
func (c *AppConfig) Validate() error {
	if err := pipelinelayout.ValidateSettings(); err != nil {
		return err
	}
	if _, err := time.LoadLocation(c.SkyWalkingTimezone); c.SkyWalkingTimezone != "" && err != nil {
		return fmt.Errorf("SkyWalking 时区无效: %s", c.SkyWalkingTimezone)
	}
	if c.EnvironmentsFile == "" {
		return fmt.Errorf("未找到环境种子文件：请通过 -environments 指定或设置 K3SOPS_CONFIG_DIR")
	}
	if _, err := os.Stat(c.EnvironmentsFile); err != nil {
		return fmt.Errorf("环境种子文件不可读 %s: %w", c.EnvironmentsFile, err)
	}
	if _, err := os.Stat(c.AccountsFile); err != nil {
		return fmt.Errorf("账号文件不可读 %s。请先执行容器 init 命令或本机 make passwd: %w", c.AccountsFile, err)
	}
	if st, err := os.Stat(c.DataDir); err != nil || !st.IsDir() {
		if mkErr := os.MkdirAll(c.DataDir, 0o700); mkErr != nil {
			return fmt.Errorf("数据目录不可用 %s: %w", c.DataDir, mkErr)
		}
	}
	if c.MetricsInterval < 5*time.Second {
		return fmt.Errorf("metrics-interval 不应低于 5s，当前 %s", c.MetricsInterval)
	}
	if c.SampleInterval <= 0 || c.SessionTTL <= 0 {
		return fmt.Errorf("sample-interval 和 session-ttl 必须大于 0")
	}
	return nil
}
