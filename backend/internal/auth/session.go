package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// newToken 生成 32 字节随机 hex token。
func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成 token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// CookieName SSE EventSource 无法携带 Authorization 头，因此同时种 HttpOnly cookie。
const CookieName = "k3sops_token"
