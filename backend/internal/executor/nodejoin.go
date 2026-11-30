package executor

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/k8s"
)

// ---------- 新服务器入群（设计文档 §5.1：预检→计划→执行→验证→收尾） ----------
//
// 安全约束：
//   - SSH 密码与 K3s node-token 只驻内存（JoinSecrets），绝不写入 jobs.jsonl/审计/日志；
//     任务重启即失效（重新提交）。
//   - 安装使用官方脚本 + 国内镜像源（INSTALL_K3S_MIRROR=cn），命令入任务日志前做 token 脱敏。
//   - 失败补偿：未注册 → 清理安装残留；已注册未就绪 → 封堵并转人工。

// JoinForm 入群表单（敏感字段用 secrets 单独传递）。
type JoinForm struct {
	Hostname   string   `json:"hostname"`
	IP         string   `json:"ip"`
	SSHPort    int      `json:"sshPort"`
	SSHUser    string   `json:"sshUser"`
	Labels     []string `json:"labels,omitempty"` // k=v
	Taints     []string `json:"taints,omitempty"` // k=v:NoSchedule
	StageFirst bool     `json:"stageFirst"`       // 加入后先 cordon，人工验收再解封
}

type JoinSecrets struct {
	SSHPassword string `json:"-"`
	NodeToken   string `json:"-"`
}

// JoinCheck 单项预检结果。
type JoinCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pass | fail | warn
	Detail string `json:"detail"`
}

// JoinReport 预检报告。
type JoinReport struct {
	Host    string      `json:"host"`
	Checks  []JoinCheck `json:"checks"`
	Allowed bool        `json:"allowed"`
}

// sshRun 在目标主机执行一条命令，返回输出（trim）。
func sshRun(host string, port int, user, password, cmd string, timeout time.Duration) (string, error) {
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // 内网首连；阶段4引入已知主机库
		Timeout:         10 * time.Second,
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return "", fmt.Errorf("SSH 连接失败 %s: %w", addr, err)
	}
	defer client.Close()
	sess, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	done := make(chan struct{})
	var buf strings.Builder
	sess.Stdout = &buf
	sess.Stderr = &buf
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	go func() { <-ctx.Done(); sess.Signal(ssh.SIGKILL) }()
	if err := sess.Run(cmd); err != nil && ctx.Err() == nil {
		close(done)
		return strings.TrimSpace(buf.String()), fmt.Errorf("命令失败(%s): %w", firstLine(cmd), err)
	}
	select {
	case <-done:
	default:
		close(done)
	}
	return strings.TrimSpace(buf.String()), nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		return s[:i]
	}
	if len(s) > 40 {
		return s[:40]
	}
	return s
}

// PreflightJoin 只读预检（SSH 到目标主机收集事实，不做任何变更）。
func (e *Executor) PreflightJoin(form JoinForm, secrets JoinSecrets) (*JoinReport, error) {
	r := &JoinReport{Host: form.IP}
	add := func(name, status, detail string) {
		r.Checks = append(r.Checks, JoinCheck{Name: name, Status: status, Detail: detail})
	}

	// 0. SSH 连通（后续检查都依赖）
	out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword, "hostname", 8*time.Second)
	if err != nil {
		add("SSH 连接", "fail", err.Error())
		r.Allowed = false
		return r, nil
	}
	add("SSH 连接", "pass", fmt.Sprintf("主机名 %s", out))
	if form.Hostname != "" && out != form.Hostname {
		add("主机名唯一性", "warn", fmt.Sprintf("目标主机实际主机名 %q 与期望 %q 不一致（安装时将以 --node-name 指定）", out, form.Hostname))
	}

	// 集群内同名节点检查
	if n, err := e.Cache.Nodes.Get(form.Hostname); err == nil && n.Name == form.Hostname {
		add("主机名唯一性", "fail", "集群中已存在同名节点 "+form.Hostname)
	} else {
		add("主机名唯一性", "pass", "集群内无同名节点")
	}

	// OS / 架构
	if out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword, "uname -m; grep PRETTY_NAME /etc/os-release | cut -d\\\" -f2", 8*time.Second); err == nil {
		lines := strings.Split(out, "\n")
		arch, osName := lines[0], ""
		if len(lines) > 1 {
			osName = lines[1]
		}
		if arch == "x86_64" {
			add("架构/系统", "pass", fmt.Sprintf("%s · %s（集群为 amd64）", arch, osName))
		} else {
			add("架构/系统", "fail", fmt.Sprintf("%s 与集群 amd64 不匹配", arch))
		}
	} else {
		add("架构/系统", "fail", err.Error())
	}

	// 资源
	if out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword, "nproc; free -m | awk '/Mem/{print $2}'; df -m / | awk 'NR==2{print $4}'; df -m /var/lib 2>/dev/null | awk 'NR==2{print $4}'", 10*time.Second); err == nil {
		lines := strings.Split(out, "\n")
		detail := fmt.Sprintf("CPU %s 核 · 内存 %s MB · 根分区剩余 %s MB", idx(lines, 0), idx(lines, 1), idx(lines, 2))
		if len(lines) > 3 && lines[3] != "" {
			detail += " · /var/lib 剩余 " + lines[3] + " MB"
		}
		status := "pass"
		if toInt(idx(lines, 1)) < 2000 || toInt(idx(lines, 2)) < 10240 {
			status = "fail"
			detail += "（内存<2G 或根分区<10G，不满足）"
		}
		add("CPU/内存/磁盘", status, detail)
	}

	// 时钟偏差
	if out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword, "date +%s", 8*time.Second); err == nil {
		if skew := abs64(time.Now().Unix() - toInt(out)); skew > 300 {
			add("时钟", "fail", fmt.Sprintf("与平台偏差 %d 秒（>300s，需先校时 NTP）", skew))
		} else {
			add("时钟", "pass", fmt.Sprintf("偏差 %d 秒", skew))
		}
	}

	// 到 API VIP 连通
	vip := strings.TrimPrefix(strings.TrimPrefix(e.apiServer(), "https://"), "http://")
	if out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword,
		fmt.Sprintf("timeout 3 bash -c '</dev/tcp/%s/6443' && echo REACHABLE || echo BLOCKED", vip), 8*time.Second); err == nil {
		if strings.Contains(out, "REACHABLE") {
			add("API VIP 连通", "pass", vip+":6443 可达")
		} else {
			add("API VIP 连通", "fail", vip+":6443 不可达（防火墙/路由）")
		}
	}

	// 已有 K3s
	if out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword,
		"command -v k3s >/dev/null && echo INSTALLED || (systemctl is-active k3s-agent k3s 2>/dev/null || echo CLEAN)", 8*time.Second); err == nil {
		switch {
		case strings.Contains(out, "INSTALLED"), strings.Contains(out, "active"):
			add("K3s 安装状态", "fail", "目标主机已有 K3s（不是空白机；重复安装需人工处理）")
		default:
			add("K3s 安装状态", "pass", "未安装 K3s（空白机）")
		}
	}

	// 端口占用
	if out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword,
		"ss -tln 2>/dev/null | grep -E ':(6443|10250|10248|2379|2380) ' || echo FREE", 8*time.Second); err == nil {
		if strings.Contains(out, "FREE") {
			add("端口占用", "pass", "6443/10250/10248/2379/2380 空闲")
		} else {
			add("端口占用", "fail", "K3s 关键端口被占用: "+out)
		}
	}

	// Token 有效性（只报告是否提供，不在预检中使用）
	if secrets.NodeToken == "" {
		add("Node Token", "fail", "未提供 K3s node-token（执行阶段必需）")
	} else {
		add("Node Token", "pass", "已提供（仅驻内存，不落盘）")
	}

	r.Allowed = true
	for _, c := range r.Checks {
		if c.Status == "fail" {
			r.Allowed = false
			break
		}
	}
	return r, nil
}

// SubmitJoin 提交入群任务（预检 + 执行 + 验证一体）。
func (e *Executor) SubmitJoin(actor, reason string, form JoinForm, secrets JoinSecrets) (string, error) {
	report, err := e.PreflightJoin(form, secrets)
	if err != nil {
		return "", err
	}
	if !report.Allowed {
		return "", fmt.Errorf("预检未通过：%s", joinFails(report))
	}
	job := &jobstore.Job{
		Type: "node-join", Actor: actor, Target: "node/" + form.Hostname, Reason: reason,
		Params: map[string]any{
			"ip": form.IP, "sshPort": form.SSHPort, "sshUser": form.SSHUser,
			"labels": form.Labels, "taints": form.Taints, "stageFirst": form.StageFirst,
			// 敏感字段（SSH 密码/token）绝不入 Params
		},
		Stages: []jobstore.Stage{{Name: "preflight"}, {Name: "install"}, {Name: "verify"}},
	}
	job.ID = newJobID("join")
	if err := e.Store.Create(job); err != nil {
		return "", err
	}
	e.JoinSecretsMu.Lock()
	e.JoinSecrets[job.ID] = secrets
	e.JoinSecretsMu.Unlock()
	e.audit(actor, "node.join", "", "node/"+form.Hostname, fmt.Sprintf("IP %s 标签 %v（原因: %s）", form.IP, form.Labels, reason), job.ID, "ok")
	go e.runJoin(job.ID, actor, form)
	return job.ID, nil
}

func joinFails(r *JoinReport) string {
	var fails []string
	for _, c := range r.Checks {
		if c.Status == "fail" {
			fails = append(fails, c.Name+": "+c.Detail)
		}
	}
	return strings.Join(fails, "；")
}

func (e *Executor) runJoin(jobID, actor string, form JoinForm) {
	e.markRunning(jobID, func() { e.runJoinLocked(jobID, actor, form) })
}

func (e *Executor) runJoinLocked(jobID, actor string, form JoinForm) {
	defer func() {
		e.JoinSecretsMu.Lock()
		delete(e.JoinSecrets, jobID)
		e.JoinSecretsMu.Unlock()
	}()

	secrets := func() JoinSecrets {
		e.JoinSecretsMu.Lock()
		defer e.JoinSecretsMu.Unlock()
		return e.JoinSecrets[jobID]
	}()

	// 预检（执行前重跑）
	e.Store.StartStage(jobID, "preflight")
	report, err := e.PreflightJoin(form, secrets)
	if err != nil || !report.Allowed {
		detail := fmt.Sprint(err)
		if err == nil {
			detail = joinFails(report)
		}
		e.Store.EndStage(jobID, "preflight", false, jobstore.StateFailedPreflight, detail)
		e.Store.SetState(jobID, jobstore.StateFailedPreflight, "预检失败: "+detail)
		e.Assets.Record(NodeAssetEvent{Node: form.Hostname, Event: "join-failed", Actor: actor, JobID: jobID, Note: "preflight"})
		return
	}
	e.Store.EndStage(jobID, "preflight", true, "", fmt.Sprintf("%d 项检查通过", len(report.Checks)))

	// 安装（幂等：已是 active 的 k3s-agent 则跳过）
	e.Store.StartStage(jobID, "install")
	e.Store.SetState(jobID, jobstore.StateExecuting, "")
	vip := e.apiServer()
	install := fmt.Sprintf(
		`if systemctl is-active k3s-agent >/dev/null 2>&1; then echo AGENT_ALREADY_ACTIVE; else `+
			`curl -sfL https://rancher-mirror.rancher.cn/k3s/k3s-install.sh | `+
			`INSTALL_K3S_MIRROR=cn K3S_URL=%s K3S_TOKEN='__TOKEN__' sh -s - agent --node-name %s %s %s; fi`,
		vip, form.Hostname, joinLabelArgs(form.Labels), joinTaintArgs(form.Taints),
	)
	cmd := strings.ReplaceAll(install, "__TOKEN__", secrets.NodeToken)
	out, err := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword, cmd, 10*time.Minute)
	safeOut := redact(out, secrets.NodeToken, secrets.SSHPassword)
	if err != nil {
		e.Store.EndStage(jobID, "install", false, jobstore.StateFailedExecute, err.Error())
		e.Store.AppendLog(jobID, "安装输出(脱敏):\n"+truncateStr(safeOut, 2000))
		// 补偿：未注册则清理残留（幂等键防重复安装）
		if _, err := e.Cache.Nodes.Get(form.Hostname); err != nil {
			e.Store.AppendLog(jobID, "未注册到集群，执行安装残留清理")
			if _, cerr := sshRun(form.IP, form.SSHPort, form.SSHUser, secrets.SSHPassword,
				"/usr/local/bin/k3s-agent-uninstall.sh 2>/dev/null || true", 2*time.Minute); cerr != nil {
				e.Store.AppendLog(jobID, "清理失败: "+cerr.Error())
			}
		}
		e.Store.SetState(jobID, jobstore.StateFailedExecute, "安装失败: "+err.Error())
		e.Assets.Record(NodeAssetEvent{Node: form.Hostname, Event: "join-failed", Actor: actor, JobID: jobID, Note: "install"})
		return
	}
	e.Store.EndStage(jobID, "install", true, "", "k3s-agent 安装命令完成")
	e.Store.AppendLog(jobID, "安装输出(脱敏):\n"+truncateStr(safeOut, 2000))

	// 验证：等待 Node Ready（180s）
	e.Store.StartStage(jobID, "verify")
	e.Store.SetState(jobID, jobstore.StateVerifying, "")
	deadline := time.Now().Add(180 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if e.cancelled(jobID) {
			e.Store.SetState(jobID, jobstore.StateCancelled, "用户取消")
			return
		}
		if n, err := e.Cache.Nodes.Get(form.Hostname); err == nil && k8s.NodeReady(n) {
			ready = true
			break
		}
		time.Sleep(3 * time.Second)
	}
	if !ready {
		// 已注册未就绪 → 封堵转人工（设计文档 §5.1 收尾）
		if n, err := e.Cache.Nodes.Get(form.Hostname); err == nil {
			_ = e.Cordon(actor, n.Name, true)
			e.Store.EndStage(jobID, "verify", false, jobstore.StateFailedVerify, "已注册但 180s 未 Ready，已封堵转人工检查")
			e.Store.SetState(jobID, jobstore.StatePartial, "节点已注册未就绪，已封堵")
			return
		}
		e.Store.EndStage(jobID, "verify", false, jobstore.StateFailedVerify, "180s 内未注册到集群")
		e.Store.SetState(jobID, jobstore.StateFailedVerify, "未注册（检查 token/网络后重试）")
		e.Assets.Record(NodeAssetEvent{Node: form.Hostname, Event: "join-failed", Actor: actor, JobID: jobID, Note: "verify"})
		return
	}

	// 可选：先封堵待人工验收再解封（设计文档 §5.1 "默认先加污点或 cordon，验收后解封"）
	if form.StageFirst {
		_ = e.Cordon(actor, form.Hostname, true)
	}
	e.Store.EndStage(jobID, "verify", true, "", "节点 Ready"+map[bool]string{true: "（已封堵待验收，解封请到节点页）", false: ""}[form.StageFirst])
	e.Store.SetState(jobID, jobstore.StateSucceeded, "入群完成")
	e.Assets.Record(NodeAssetEvent{Node: form.Hostname, Event: "join-ready", Actor: actor, JobID: jobID, Note: "IP " + form.IP})
}

func joinLabelArgs(ls []string) string {
	var b strings.Builder
	for _, l := range ls {
		if k, v, ok := strings.Cut(l, "="); ok && k != "" {
			fmt.Fprintf(&b, " --node-label %s=%s", k, v)
		}
	}
	return b.String()
}

func joinTaintArgs(ts []string) string {
	var b strings.Builder
	for _, t := range ts {
		if k, rest, ok := strings.Cut(t, "="); ok && k != "" {
			fmt.Fprintf(&b, " --node-taint %s=%s", k, rest)
		}
	}
	return b.String()
}

// redact 把敏感串替换为 ***。
func redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if len(sec) >= 6 {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n…(截断)"
}

func toInt(s string) int64 {
	var v int64
	neg := false
	i := 0
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		neg = s[i] == '-'
		i++
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			break
		}
		v = v*10 + int64(s[i]-'0')
	}
	if neg {
		return -v
	}
	return v
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

func idx(ss []string, i int) string {
	if i < len(ss) {
		return ss[i]
	}
	return "?"
}

// apiServer 返回 VIP 地址（带协议）。
func (e *Executor) apiServer() string {
	return e.APIEndpoint
}
