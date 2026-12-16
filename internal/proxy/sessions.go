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
	bytesIn  atomic.Int64           // cliente -> servidor
	bytesOut atomic.Int64           // servidor -> cliente
	kick     func()                 // fecha a conexão do jogador
	kicked   atomic.Pointer[string] // motivo, se o painel desconectou
}

// SessionInfo é uma cópia de uma Session para leitura (painel, métricas).
type SessionInfo struct {
	ID       uint64    `json:"id"`
	Player   string    `json:"player"`
	IP       string    `json:"ip"`
	Host     string    `json:"host"`
	Route    string    `json:"route"`
	Backend  string    `json:"backend"`
	Started  time.Time `json:"started"`
	BytesIn  int64     `json:"bytes_in"`
	BytesOut int64     `json:"bytes_out"`
}

// Sessions guarda os jogadores conectados no momento.
type Sessions struct {
	mu      sync.Mutex
	next    uint64
	m       map[uint64]*Session
	changed chan struct{} // fecha (e é trocado) a cada entrada ou saída
}

func NewSessions() *Sessions {
	return &Sessions{m: map[uint64]*Session{}, changed: make(chan struct{})}
}

// Changed devolve um canal que fecha na próxima entrada ou saída.
func (s *Sessions) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// notify avisa quem espera em Changed. Chamar com s.mu travado.
func (s *Sessions) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// locked roda fn com as sessões travadas.
func (s *Sessions) locked(fn func(map[uint64]*Session)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.m)
}

func (s *Sessions) add(sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	sess.ID = s.next
	s.m[sess.ID] = sess
	s.notify()
}

// remove tira a sessão e, na mesma trava, roda done (que soma os bytes dela
// nos contadores).
func (s *Sessions) remove(id uint64, done func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
	if done != nil {
		done()
	}
	s.notify()
}

// Kick fecha a conexão da sessão id, guardando o motivo para o histórico.
// Devolve false se ela não existe mais.
func (s *Sessions) Kick(id uint64, reason string) bool {
	s.mu.Lock()
	sess, ok := s.m[id]
	s.mu.Unlock()
	if ok {
		sess.kicked.CompareAndSwap(nil, &reason)
		if sess.kick != nil {
			sess.kick()
		}
	}
	return ok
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
