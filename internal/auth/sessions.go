package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"sync"
	"time"
)

const (
	// SessionIdle é quanto tempo sem uso derruba a sessão.
	SessionIdle = 12 * time.Hour
	// SessionMax é o tempo máximo de uma sessão, mesmo em uso.
	SessionMax = 7 * 24 * time.Hour
)

// Session é um login ativo no painel. Só o hash do token fica em memória.
type Session struct {
	ID        string    `json:"id"` // identificador curto (não é o token)
	Username  string    `json:"username"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	Created   time.Time `json:"created"`
	LastSeen  time.Time `json:"last_seen"`
}

// Sessions guarda as sessões ativas. Elas ficam só em memória: reiniciar o
// portalframe desloga todo mundo.
type Sessions struct {
	mu  sync.Mutex
	m   map[string]*Session // chave: sha256(token)
	now func() time.Time
}

func NewSessions() *Sessions { return &Sessions{m: map[string]*Session{}, now: time.Now} }

func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Create abre uma sessão e devolve o token (que vai no cookie).
func (s *Sessions) Create(username, ip, userAgent string) (token string, sess Session) {
	token = randomToken(32)
	now := s.now()
	ns := &Session{
		ID: randomToken(9), Username: username, IP: ip, UserAgent: truncate(userAgent, 200),
		Created: now, LastSeen: now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(now)
	s.m[tokenKey(token)] = ns
	return token, *ns
}

// Validate confere o token e renova o "visto por último".
func (s *Sessions) Validate(token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	now := s.now()
	key := tokenKey(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.m[key]
	if !ok {
		return Session{}, false
	}
	if now.Sub(sess.LastSeen) > SessionIdle || now.Sub(sess.Created) > SessionMax {
		delete(s.m, key)
		return Session{}, false
	}
	sess.LastSeen = now
	return *sess, true
}

// Revoke encerra a sessão do token.
func (s *Sessions) Revoke(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, tokenKey(token))
}

// RevokeID encerra a sessão com esse ID, se for do usuário. Devolve se achou.
func (s *Sessions) RevokeID(username, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, sess := range s.m {
		if sess.ID == id && sess.Username == username {
			delete(s.m, k)
			return true
		}
	}
	return false
}

// RevokeUser encerra as sessões do usuário, menos a do ID exceptID (se houver).
func (s *Sessions) RevokeUser(username, exceptID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k, sess := range s.m {
		if sess.Username == username && sess.ID != exceptID {
			delete(s.m, k)
			n++
		}
	}
	return n
}

// ListUser devolve as sessões ativas do usuário, das mais recentes para as mais antigas.
func (s *Sessions) ListUser(username string) []Session {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(now)
	var out []Session
	for _, sess := range s.m {
		if sess.Username == username {
			out = append(out, *sess)
		}
	}
	slices.SortFunc(out, func(a, b Session) int { return b.LastSeen.Compare(a.LastSeen) })
	return out
}

func (s *Sessions) gcLocked(now time.Time) {
	for k, sess := range s.m {
		if now.Sub(sess.LastSeen) > SessionIdle || now.Sub(sess.Created) > SessionMax {
			delete(s.m, k)
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
