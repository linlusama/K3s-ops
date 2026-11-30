package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// 明文复制（secret reveal）
//
// 展示接口（applicationFileBody / handleSecretDetail）始终脱敏；只有用户在页面上点击
// 「复制/下载」或打开单个敏感文件时，前端才调用这里的接口取回真实值并直接写入剪贴板。
// 约束：
//   - 需要 secrets.reveal 权限（内置角色仅管理员默认拥有），并按该权限的数据范围校验；
//   - 响应 Cache-Control: no-store；
//   - 审计只记录“谁、何时、取了哪个 Secret 的哪个键/哪份配置”，从不记录值；
//   - 集群资源清单（Deployment/Pod/Service…）不开放明文，避免一键导出内嵌凭据。
const (
	secretRevealEncodingUTF8   = "utf-8"
	secretRevealEncodingBase64 = "base64"
)

type secretRevealRequest struct {
	// Purpose 说明前端取值的用途：copy（复制到剪贴板）、download（下载文件）、
	// prefetch（打开文件时预取，保证点击复制时能在用户手势内同步写剪贴板）。
	Purpose string `json:"purpose"`
}

type secretReveal struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Resource  string `json:"resource"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	Encoding  string `json:"encoding"`
	ReadAt    string `json:"readAt"`
}

func revealPurpose(c *gin.Context) string {
	var req secretRevealRequest
	if c.Request.Body != nil {
		_ = c.ShouldBindJSON(&req) // 请求体可省略
	}
	switch req.Purpose {
	case "download", "prefetch":
		return req.Purpose
	}
	return "copy"
}

// secretRevealPlaintext 把 Secret.Data 的字节转成可直接粘贴的文本：
// 合法 UTF-8 文本原样返回，二进制内容退回 base64 并标注编码，绝不猜测或改写。
func secretRevealPlaintext(data []byte) (string, string) {
	if utf8.Valid(data) && !strings.ContainsRune(string(data), '\x00') {
		return string(data), secretRevealEncodingUTF8
	}
	return base64.StdEncoding.EncodeToString(data), secretRevealEncodingBase64
}

func (s *Server) revealAudit(c *gin.Context, purpose, kind, resource, key string) {
	purposes := map[string]string{"copy": "复制到剪贴板", "download": "下载文件", "prefetch": "打开文件时预取"}
	if key == "" {
		c.Set("auditSummary", fmt.Sprintf("读取 %s %s 明文（%s，值不记录）", kind, resource, purposes[purpose]))
		return
	}
	c.Set("auditSummary", fmt.Sprintf("读取 %s %s / %s 明文（%s，值不记录）", kind, resource, key, purposes[purpose]))
}

// revealSecretKey 返回 Secret 单个键的明文。
func (s *Server) revealSecretKey(ctx context.Context, ns, resource, key string) (secretReveal, int, error) {
	out := secretReveal{Namespace: ns, Kind: "Secret", Resource: resource, Key: key, ReadAt: time.Now().UTC().Format(time.RFC3339)}
	secret, err := s.clientset.CoreV1().Secrets(ns).Get(ctx, resource, metav1.GetOptions{})
	if err != nil {
		return out, 404, fmt.Errorf("Secret 已删除或暂不可读取")
	}
	data, exists := secret.Data[key]
	if !exists {
		return out, 404, fmt.Errorf("Secret 键已删除，请刷新文件列表")
	}
	out.Value, out.Encoding = secretRevealPlaintext(data)
	return out, 200, nil
}

// handleSecretKeyReveal POST /namespaces/{ns}/secrets/{name}/keys/{key}/reveal
// 集群配置页 Secret 详情：按单个键取明文。
func (s *Server) handleSecretKeyReveal(c *gin.Context) {
	s = s.forRequest(c)
	c.Header("Cache-Control", "no-store")
	ns, name, key := c.Param("ns"), c.Param("name"), c.Param("key")
	if !s.applicationFileScope(actor(c), "secrets.reveal", ns, "secret", name) {
		Fail(c, http.StatusForbidden, "当前账号无权复制密钥明文，请联系管理员调整角色权限")
		return
	}
	s.revealAudit(c, revealPurpose(c), "Secret", name, key)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	out, status, err := s.revealSecretKey(ctx, ns, name, key)
	if err != nil {
		Fail(c, status, "%s", err)
		return
	}
	s.OK(c, out)
}

// handleApplicationFileReveal POST /namespaces/{ns}/workloads/{kind}/{name}/files/{fileId}/reveal?source=…
// 应用配置文件面板：按文件取明文（Secret 单键 / ConfigMap 键或整体 / Nacos 配置）。
func (s *Server) handleApplicationFileReveal(c *gin.Context) {
	s = s.forRequest(c)
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()
	source := c.DefaultQuery("source", "config")
	index, code, err := s.applicationFiles(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"), source)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	id := c.Param("fileId")
	for _, file := range index.Files {
		if file.ID != id {
			continue
		}
		if !file.Available {
			Fail(c, http.StatusForbidden, "%s", file.Reason)
			return
		}
		s.revealAudit(c, revealPurpose(c), file.Kind, file.Resource, file.Key)
		out, status, err := s.applicationFileReveal(ctx, file, index)
		if err != nil {
			Fail(c, status, "%s", err)
			return
		}
		s.OK(c, out)
		return
	}
	Fail(c, 409, "应用或文件关联已变化，请刷新文件列表")
}

func (s *Server) applicationFileReveal(ctx context.Context, file applicationFile, index applicationFileIndex) (secretReveal, int, error) {
	out := secretReveal{Namespace: index.Namespace, Kind: file.Kind, Resource: file.Resource, Key: file.Key, ReadAt: time.Now().UTC().Format(time.RFC3339)}
	switch file.Kind {
	case "Secret":
		if file.Key == "" {
			// 整个 Secret 是多份凭据的集合，不提供“一键导出全部明文”；按单个键复制。
			return out, 400, fmt.Errorf("Secret 整体不支持明文复制，请选择具体键复制其值")
		}
		return s.revealSecretKey(ctx, index.Namespace, file.Resource, file.Key)
	case "ConfigMap":
		cm, err := s.clientset.CoreV1().ConfigMaps(index.Namespace).Get(ctx, file.Resource, metav1.GetOptions{})
		if err != nil {
			return out, 404, fmt.Errorf("ConfigMap 已删除或暂不可读取")
		}
		if file.Key != "" {
			if value, ok := cm.Data[file.Key]; ok {
				out.Value, out.Encoding = value, secretRevealEncodingUTF8
				return out, 200, nil
			}
			if value, ok := cm.BinaryData[file.Key]; ok {
				out.Value, out.Encoding = secretRevealPlaintext(value)
				return out, 200, nil
			}
			return out, 404, fmt.Errorf("配置键已删除，请刷新文件列表")
		}
		metadata := map[string]any{"name": cm.Name, "namespace": cm.Namespace}
		if len(cm.Labels) > 0 {
			metadata["labels"] = cm.Labels
		}
		object := map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": metadata, "data": cm.Data}
		if len(cm.BinaryData) > 0 {
			binary := map[string]string{}
			for key := range cm.BinaryData {
				binary[key] = "[BINARY CONTENT]"
			}
			object["binaryData"] = binary
		}
		raw, err := yaml.Marshal(object)
		if err != nil {
			return out, 500, fmt.Errorf("无法生成 YAML 清单")
		}
		out.Value, out.Encoding = string(raw), secretRevealEncodingUTF8
		return out, 200, nil
	case "Nacos":
		if s.nacos == nil {
			return out, 503, fmt.Errorf("Nacos 连接暂不可读取")
		}
		profile, ok := applicationNacosProfiles()[file.nacos.Binding.Profile]
		if !ok {
			return out, 409, fmt.Errorf("Nacos 关联已变化，请刷新列表")
		}
		client, err := s.nacosApplicationClient(ctx, profile)
		if err != nil {
			return out, 503, fmt.Errorf("Nacos 连接暂不可读取")
		}
		value, err := client.GetConfig(profile.Tenant, file.Resource, file.Key)
		if err != nil {
			return out, 503, fmt.Errorf("Nacos 配置不存在、连接不可用或应用账号无读取权限")
		}
		out.Value, out.Encoding = value, secretRevealEncodingUTF8
		return out, 200, nil
	}
	return out, 409, fmt.Errorf("此文件为集群资源清单，不支持明文复制；展示内容已是脱敏后的定义")
}
