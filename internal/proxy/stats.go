package proxy

import (
	"maps"
	"sync"
)

// RouteStats são os contadores de um servidor desde que o proxy subiu.
type RouteStats struct {
	Logins  int64 `json:"logins"`  // jogadores que entraram
	Pings   int64 `json:"pings"`   // consultas da lista de servidores
	Offline int64 `json:"offline"` // tentativas de entrar com ele offline
	BytesIn int64 `json:"bytes_in"`
	// BytesOut são os bytes enviados aos jogadores (servidor -> cliente).
	BytesOut int64 `json:"bytes_out"`
}

// Stats são os contadores do proxy desde que ele subiu. Os bytes incluem
// as sessões ainda abertas.
type Stats struct {
	Connections int64                 `json:"connections"`  // conexões TCP aceitas
	RateLimited int64                 `json:"rate_limited"` // recusadas pelo limite por IP
	Invalid     int64                 `json:"invalid"`      // handshake inválido ou ping legado
	UnknownHost int64                 `json:"unknown_host"` // endereço sem servidor
	Banned      int64                 `json:"banned"`       // barradas por ban (IP ou nick)
	Routes      map[string]RouteStats `json:"routes"`
}

type counters struct {
	mu sync.Mutex
	st Stats
}

func newCounters() *counters { return &counters{st: Stats{Routes: map[string]RouteStats{}}} }

func (c *counters) add(fn func(st *Stats)) {
	c.mu.Lock()
	fn(&c.st)
	c.mu.Unlock()
}

func (c *counters) route(name string, fn func(r *RouteStats)) {
	c.add(func(st *Stats) {
		r := st.Routes[name]
		fn(&r)
		st.Routes[name] = r
	})
}

func (c *counters) snapshot() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.st
	out.Routes = maps.Clone(c.st.Routes)
	return out
}

// Stats devolve os contadores do proxy, somando os bytes das sessões abertas.
// Lê as sessões e os contadores juntos (sob a trava das sessões), para os
// bytes de quem acabou de sair não sumirem nem aparecerem em dobro.
func (s *Server) Stats() Stats {
	var st Stats
	s.sessions.locked(func(m map[uint64]*Session) {
		st = s.counters.snapshot()
		for _, sess := range m {
			r := st.Routes[sess.Route]
			r.BytesIn += sess.bytesIn.Load()
			r.BytesOut += sess.bytesOut.Load()
			st.Routes[sess.Route] = r
		}
	})
	return st
}

// Changed devolve um canal que fecha na próxima vez que alguém entrar ou sair.
func (s *Server) Changed() <-chan struct{} { return s.sessions.Changed() }
