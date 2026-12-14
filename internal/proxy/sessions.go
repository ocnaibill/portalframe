package proxy

import (
	"cmp"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Session é um jogador conectado através do proxy.
type Session struct {
	ID       uint64
	Player   string
	IP       string
	Host     string
	Route    string
	Backend  string
	Started  time.Time
	bytesIn  atomic.Int64 // cliente -> servidor
	bytesOut atomic.Int64 // servidor -> cliente
}

// SessionInfo é uma cópia de uma Session para leitura (painel, métricas).
type SessionInfo struct {
	ID       uint64
	Player   string
	IP       string
	Host     string
	Route    string
	Backend  string
	Started  time.Time
	BytesIn  int64
	BytesOut int64
}

// Sessions guarda os jogadores conectados no momento.
type Sessions struct {
	mu   sync.Mutex
	next uint64
	m    map[uint64]*Session
}

func NewSessions() *Sessions { return &Sessions{m: map[uint64]*Session{}} }

func (s *Sessions) add(sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	sess.ID = s.next
	s.m[sess.ID] = sess
}

func (s *Sessions) remove(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
}

// List devolve as sessões ativas, das mais antigas para as mais novas.
func (s *Sessions) List() []SessionInfo {
	s.mu.Lock()
	out := make([]SessionInfo, 0, len(s.m))
	for _, v := range s.m {
		out = append(out, SessionInfo{
			ID: v.ID, Player: v.Player, IP: v.IP, Host: v.Host, Route: v.Route,
			Backend: v.Backend, Started: v.Started,
			BytesIn: v.bytesIn.Load(), BytesOut: v.bytesOut.Load(),
		})
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b SessionInfo) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// countingWriter soma os bytes que passam por ele.
type countingWriter struct {
	w io.Writer
	n *atomic.Int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(int64(n))
	return n, err
}
