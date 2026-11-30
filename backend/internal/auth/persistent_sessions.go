package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var ErrSessionPersistence = errors.New("会话存储暂不可用")

type diskSession struct {
	Username       string    `json:"username"`
	AccountVersion string    `json:"accountVersion"`
	ExpiresAt      time.Time `json:"expiresAt"`
}
type sessionFile struct {
	Version  int                    `json:"version"`
	Sessions map[string]diskSession `json:"sessions"`
}

func tokenDigest(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func accountVersion(u User) string {
	roles := []string{}
	for _, id := range u.RoleIDs() {
		roles = append(roles, string(id))
	}
	// A single role hashes exactly as before, preserving existing login sessions.
	return tokenDigest(u.Username + "\x00" + u.PasswordHash + "\x00" + strings.Join(roles, "\x00"))
}

// EnableSessionPersistence keeps login state outside binary/frontend releases.
// Passwords, permissions, cookies and raw bearer tokens are never serialized.
func (s *Store) EnableSessionPersistence(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if path == "" || s.sessionPath != "" {
		return fmt.Errorf("会话存储路径无效或已初始化")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("创建会话目录: %w", err)
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("会话存储必须是普通文件")
		}
		if info.Mode().Perm()&0077 != 0 {
			if err = os.Chmod(path, 0600); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("读取会话存储: %w", err)
	}
	loaded := map[string]session{}
	if err == nil {
		var doc sessionFile
		if json.Unmarshal(data, &doc) != nil || doc.Version != 1 || doc.Sessions == nil {
			return fmt.Errorf("会话存储格式无效，请核对持久化目录")
		}
		now := s.now()
		for digest, row := range doc.Sessions {
			decoded, e := hex.DecodeString(digest)
			if e != nil || len(decoded) != 32 || !now.Before(row.ExpiresAt) {
				continue
			}
			u, ok := s.users[row.Username]
			if !ok || u.Disabled || accountVersion(u) != row.AccountVersion {
				continue
			}
			loaded[digest] = session{user: u, expiresAt: row.ExpiresAt}
		}
	}
	for digest, row := range s.sessions {
		loaded[digest] = row
	}
	previous := s.sessions
	s.sessions = loaded
	s.sessionPath = path
	if err = s.persistSessionsLocked(); err != nil {
		s.sessions = previous
		s.sessionPath = ""
		return fmt.Errorf("初始化会话存储: %w", err)
	}
	return nil
}

func (s *Store) persistSessionsLocked() error {
	if s.sessionPath == "" {
		return nil
	}
	now := s.now()
	doc := sessionFile{Version: 1, Sessions: map[string]diskSession{}}
	for digest, row := range s.sessions {
		u, ok := s.users[row.user.Username]
		if !now.Before(row.expiresAt) || !ok || u.Disabled || accountVersion(u) != accountVersion(row.user) {
			delete(s.sessions, digest)
			continue
		}
		doc.Sessions[digest] = diskSession{Username: row.user.Username, AccountVersion: accountVersion(row.user), ExpiresAt: row.expiresAt}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.sessionPath), ".sessions-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), s.sessionPath)
	}
	if err == nil {
		s.lastSessionSave = now
	}
	return err
}

func (s *Store) FlushSessions() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistSessionsLocked()
}
