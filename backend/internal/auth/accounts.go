// Package auth provides bcrypt accounts and revocable, persistent opaque sessions.
package auth

import (
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

// User 登录账号。
type User struct {
	ID           string `yaml:"id,omitempty" json:"id,omitempty"`
	TokenEpoch   string `yaml:"tokenEpoch,omitempty" json:"-"`
	Disabled     bool   `yaml:"disabled,omitempty" json:"disabled"`
	Username     string `yaml:"username" json:"username"`
	DisplayName  string `yaml:"displayName" json:"displayName"`
	PasswordHash string `yaml:"passwordHash" json:"-"`
	Role         Role   `yaml:"role" json:"role"` // admin | operator | viewer（空视为 viewer）
	Roles        []Role `yaml:"roles,omitempty" json:"roles"`
}

type accountsFile struct {
	Roles []RoleDefinition `yaml:"roles,omitempty"`
	Users []User           `yaml:"users"`
}

// Store 账号与会话存储。
type Store struct {
	path  string
	roles map[Role]RoleDefinition
	users map[string]User
	ttl   time.Duration

	mu              sync.Mutex
	sessions        map[string]session // SHA-256 token digest -> session
	sessionPath     string
	lastSessionSave time.Time
	personalPath    string
	personalTokens  map[string]personalTokenRecord
	now             func() time.Time

	failsMu sync.Mutex
	fails   map[string]*failRecord // 登录失败限速
}

type session struct {
	user      User
	expiresAt time.Time
}

type failRecord struct {
	count     int
	lockUntil time.Time
}

// LoadAccounts 读取账号文件。
func LoadAccounts(path string) (*Store, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取账号文件: %w", err)
	}
	var af accountsFile
	if err := yaml.Unmarshal(raw, &af); err != nil {
		return nil, fmt.Errorf("解析账号文件 %s: %w", path, err)
	}
	if len(af.Users) == 0 {
		return nil, fmt.Errorf("账号文件 %s 未定义任何用户", path)
	}
	roles := builtinRoles()
	for _, r := range af.Roles {
		if _, exists := roles[r.ID]; exists {
			return nil, fmt.Errorf("重复角色 %s", r.ID)
		}
		if err := validateRole(r); err != nil {
			return nil, err
		}
		roles[r.ID] = r
	}
	m := make(map[string]User, len(af.Users))
	for _, u := range af.Users {
		if u.Username == "" || u.PasswordHash == "" {
			return nil, fmt.Errorf("账号 %q 缺少 username 或 passwordHash", u.Username)
		}
		u, err = normalizeUserRoles(u, roles)
		if err != nil {
			return nil, fmt.Errorf("账号 %q: %w", u.Username, err)
		}
		if _, exists := m[u.Username]; exists {
			return nil, fmt.Errorf("重复账号")
		}
		m[u.Username] = u
	}
	return &Store{path: path, roles: roles, users: m, ttl: 12 * time.Hour, sessions: map[string]session{}, fails: map[string]*failRecord{}, now: time.Now}, nil
}

// SetTTL 覆盖会话有效期。
func (s *Store) SetTTL(ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ttl > 0 {
		s.ttl = ttl
	}
}
func (s *Store) SessionTTL() time.Duration { s.mu.Lock(); defer s.mu.Unlock(); return s.ttl }

const maxFails = 5

// Login 校验账密；成功创建 session 并返回 token。
// 同用户名连续失败 5 次锁定 60s（内存计数，阶段1够用）。
func (s *Store) Login(username, password string) (token string, user User, err error) {
	s.failsMu.Lock()
	fr, ok := s.fails[username]
	if ok && time.Now().Before(fr.lockUntil) {
		until := fr.lockUntil.Format("15:04:05")
		s.failsMu.Unlock()
		return "", User{}, fmt.Errorf("失败次数过多，已锁定至 %s", until)
	}
	s.failsMu.Unlock()

	s.mu.Lock()
	u, ok := s.users[username]
	s.mu.Unlock()
	if !ok || u.Disabled || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		s.recordFail(username)
		return "", User{}, fmt.Errorf("用户名或密码错误")
	}

	s.failsMu.Lock()
	delete(s.fails, username)
	s.failsMu.Unlock()

	token, err = newToken()
	if err != nil {
		return "", User{}, err
	}
	s.mu.Lock()
	if current, exists := s.users[username]; !exists || current.Disabled || accountVersion(current) != accountVersion(u) {
		s.mu.Unlock()
		return "", User{}, fmt.Errorf("账号已变更，请重新登录")
	}
	key := tokenDigest(token)
	s.sessions[key] = session{user: cloneUser(u), expiresAt: s.now().Add(s.ttl)}
	if err = s.persistSessionsLocked(); err != nil {
		delete(s.sessions, key)
		s.mu.Unlock()
		return "", User{}, fmt.Errorf("%w: 登录会话未保存", ErrSessionPersistence)
	}
	s.mu.Unlock()
	return token, cloneUser(u), nil
}

func (s *Store) recordFail(username string) {
	s.failsMu.Lock()
	defer s.failsMu.Unlock()
	fr := s.fails[username]
	if fr == nil {
		fr = &failRecord{}
		s.fails[username] = fr
	}
	fr.count++
	if fr.count >= maxFails {
		fr.count = 0
		fr.lockUntil = time.Now().Add(60 * time.Second)
	}
}

// Validate 校验 token；滑动续期。
func (s *Store) Validate(token string) (User, bool) {
	if len(token) >= 8 && token[:8] == "ops_pat_" {
		return User{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := tokenDigest(token)
	sess, ok := s.sessions[key]
	if !ok {
		return User{}, false
	}
	now := s.now()
	u, exists := s.users[sess.user.Username]
	if !now.Before(sess.expiresAt) || !exists || u.Disabled || accountVersion(u) != accountVersion(sess.user) {
		delete(s.sessions, key)
		_ = s.persistSessionsLocked()
		return User{}, false
	}
	sess.expiresAt = now.Add(s.ttl)
	s.sessions[key] = sess
	interval := time.Minute
	if s.ttl/10 < interval {
		interval = s.ttl / 10
	}
	if now.Sub(s.lastSessionSave) >= interval {
		// A temporary disk failure must not turn a still-valid session into a
		// 401. The next request and graceful shutdown retry the renewal write.
		_ = s.persistSessionsLocked()
	}
	return cloneUser(u), true
}

// Logout 注销 token。
func (s *Store) Logout(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := tokenDigest(token)
	previous, exists := s.sessions[key]
	delete(s.sessions, key)
	if err := s.persistSessionsLocked(); err != nil {
		if exists {
			s.sessions[key] = previous
		}
		return fmt.Errorf("%w: 注销未保存，请重试", ErrSessionPersistence)
	}
	return nil
}

// UserCount 账号数（健康检查用）。
func (s *Store) UserCount() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.users) }
