// Package middleware 中间件健康探测（设计文档 §6.2：MySQL/Redis Sentinel/ES 专属卡片，
// 不直接套用 Pod 存活）。探测走局域网直连地址（NodePort），凭据来自环境变量。
// MySQL：TCP + 协议握手读 server 版本（无需认证）；Redis：RESP 协议 SENTINEL masters；
// ES：/_cluster/health（Basic Auth）。
package middleware

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Config 中间件连接信息（环境变量可覆盖）。
type Config struct {
	MySQLAddr string // host:port
	RedisAddr string // sentinel host:port
	RedisPass string
	ESURL     string
	ESUser    string
	ESPass    string
}

// ConfigFromEnv 从部署环境读取可选探测目标。
func ConfigFromEnv() Config {
	return Config{
		MySQLAddr: os.Getenv("K3SOPS_MYSQL_ADDR"),
		RedisAddr: os.Getenv("K3SOPS_REDIS_SENTINEL_ADDR"),
		RedisPass: os.Getenv("K3SOPS_REDIS_PASS"),
		ESURL:     os.Getenv("K3SOPS_ES_URL"),
		ESUser:    os.Getenv("K3SOPS_ES_USER"),
		ESPass:    os.Getenv("K3SOPS_ES_PASS"),
	}
}

// Status 单个中间件健康状态。
type Status struct {
	Kind      string `json:"kind"`   // mysql | redis | elasticsearch
	Status    string `json:"status"` // up | down | unknown
	Detail    string `json:"detail"`
	Version   string `json:"version,omitempty"`
	Addr      string `json:"addr"`
	LatencyMS int64  `json:"latencyMs"`
}

// CheckAll 并行探测三件套。
func CheckAll(cfg Config) []Status {
	out := make([]Status, 3)
	done := make(chan int, 3)
	go func() { out[0] = checkMySQL(cfg.MySQLAddr); done <- 0 }()
	go func() { out[1] = checkRedis(cfg.RedisAddr, cfg.RedisPass); done <- 1 }()
	go func() { out[2] = checkES(cfg.ESURL, cfg.ESUser, cfg.ESPass); done <- 2 }()
	for i := 0; i < 3; i++ {
		<-done
	}
	return out
}

// checkMySQL TCP 连接 + 解析初始握手包的 server 版本（协议第 5 字节起为版本字符串）。
func checkMySQL(addr string) Status {
	s := Status{Kind: "mysql", Status: "unknown", Addr: addr}
	if strings.TrimSpace(addr) == "" {
		s.Detail = "未配置连接地址"
		return s
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, 4*time.Second)
	if err != nil {
		s.Status = "down"
		s.Detail = "连接失败: " + err.Error()
		return s
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	// 读取初始握手包头（4字节）+ 包体首部
	head := make([]byte, 4)
	if _, err := readFull(conn, head); err != nil {
		s.Status = "down"
		s.Detail = "读取握手失败: " + err.Error()
		return s
	}
	plen := int(head[0]) | int(head[1])<<8 | int(head[2])<<16
	if plen <= 0 || plen > 200 {
		s.Status = "down"
		s.Detail = "握手包长度异常"
		return s
	}
	body := make([]byte, plen)
	if _, err := readFull(conn, body); err != nil {
		s.Status = "down"
		s.Detail = "读取握手失败"
		return s
	}
	// body[0]=protocol version, 之后是 NUL 结尾的 server version
	if body[0] != 10 {
		s.Status = "unknown"
		s.Detail = "非 MySQL 协议"
		return s
	}
	end := 1
	for end < len(body) && body[end] != 0 {
		end++
	}
	s.Version = string(body[1:end])
	s.Status = "up"
	s.Detail = "协议握手正常"
	s.LatencyMS = time.Since(start).Milliseconds()
	return s
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := conn.Read(buf[n:])
		if err != nil {
			return n, err
		}
		n += m
	}
	return n, nil
}

// checkRedis RESP 协议：AUTH（如需）→ SENTINEL masters → 解析 master 状态。
func checkRedis(addr, pass string) Status {
	s := Status{Kind: "redis", Status: "unknown", Addr: addr}
	if strings.TrimSpace(addr) == "" {
		s.Detail = "未配置 Sentinel 地址"
		return s
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, 4*time.Second)
	if err != nil {
		s.Status = "down"
		s.Detail = "连接失败: " + err.Error()
		return s
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(conn)

	if pass != "" {
		if err := respCmd(r, conn, "AUTH", pass); err != nil {
			s.Status = "down"
			s.Detail = "AUTH 失败: " + err.Error()
			return s
		}
	}
	// 31379 是 HAProxy 主节点代理而非 Sentinel 端口——先试 PING，再试 SENTINEL masters
	pong, err := respCmdRaw(r, conn, "PING")
	if err != nil {
		s.Status = "down"
		s.Detail = "PING 失败: " + err.Error()
		return s
	}
	s.Status = "up"
	s.Detail = "PING " + strings.TrimSpace(pong)
	s.Version = ""
	// SENTINEL masters（若地址恰为 Sentinel 端口则补充 master 信息）
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	out, err := respCmdRaw(r, conn, "SENTINEL", "masters")
	if err == nil {
		if master := parseSentinelMaster(out); master != "" {
			s.Detail = "Sentinel: " + master
		}
	}
	s.LatencyMS = time.Since(start).Milliseconds()
	return s
}

// parseSentinelMaster 从 RESP 嵌套数组文本中抽 name/status/ip:port。
func parseSentinelMaster(raw string) string {
	fields := splitRESPArray(raw)
	get := func(key string) string {
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == key {
				return fields[i+1]
			}
		}
		return ""
	}
	name, status, ip, port := get("name"), get("status"), get("ip"), get("port")
	if name == "" {
		return ""
	}
	return fmt.Sprintf("%s status=%s %s:%s", name, status, ip, port)
}

func splitRESPArray(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "$") || strings.HasPrefix(line, "*") {
			continue
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// checkES /_cluster/health（Basic Auth）。
func checkES(baseURL, user, pass string) Status {
	s := Status{Kind: "elasticsearch", Status: "unknown", Addr: baseURL}
	if strings.TrimSpace(baseURL) == "" {
		s.Detail = "未配置连接地址"
		return s
	}
	start := time.Now()
	req, _ := http.NewRequest("GET", strings.TrimRight(baseURL, "/")+"/_cluster/health", nil)
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		s.Status = "down"
		s.Detail = "请求失败: " + err.Error()
		return s
	}
	defer resp.Body.Close()
	var h struct {
		Status      string `json:"status"`
		NumberNodes int    `json:"number_of_nodes"`
		Version     string `json:"-"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&h)
	if resp.StatusCode == 401 {
		s.Status = "unknown"
		s.Detail = "认证失败（检查 K3SOPS_ES_USER/PASS）"
		return s
	}
	if resp.StatusCode != 200 {
		s.Status = "down"
		s.Detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return s
	}
	s.Status = "up"
	if h.Status == "green" {
		s.Detail = fmt.Sprintf("集群 %s · %d 节点", h.Status, h.NumberNodes)
	} else {
		s.Status = "up"
		s.Detail = fmt.Sprintf("集群 %s（注意）· %d 节点", h.Status, h.NumberNodes)
	}
	s.LatencyMS = time.Since(start).Milliseconds()
	return s
}

// respCmdRaw 发送 RESP 命令并返回原始文本响应。
func respCmdRaw(r *bufio.Reader, conn net.Conn, args ...string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := conn.Write([]byte(b.String())); err != nil {
		return "", err
	}
	// 读一行首响应（简化：读到 +OK/-ERR/$N 或数字行即返回；对 SENTINEL 再读若干行）
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	if strings.HasPrefix(line, "-") {
		return "", fmt.Errorf("%s", line[1:])
	}
	// 简单行（+PONG / :1）直接返回
	if strings.HasPrefix(line, "+") || strings.HasPrefix(line, ":") {
		return line[1:], nil
	}
	// $N 或 *N：读取后续 N 行/嵌套内容（最多 200 行防溢出）
	out := []string{line}
	for i := 0; i < 200; i++ {
		l, err := r.ReadString('\n')
		if err != nil {
			break
		}
		out = append(out, strings.TrimRight(l, "\r\n"))
		// Sentinel masters 返回嵌套数组 *1 后跟 *N；读到不再有新数据即止（bufio 缓冲空时 ReadString 阻塞——
		// 依赖 deadline 兜底）
		if len(l) == 0 {
			break
		}
	}
	return strings.Join(out, "\n"), nil
}

// respCmd 发送并断言成功（+ 开头）。
func respCmd(r *bufio.Reader, conn net.Conn, args ...string) error {
	out, err := respCmdRaw(r, conn, args...)
	if err != nil {
		return err
	}
	if strings.HasPrefix(strings.TrimSpace(out), "OK") || strings.HasPrefix(strings.TrimSpace(out), "PONG") {
		return nil
	}
	return fmt.Errorf("非 OK 响应: %s", out)
}
