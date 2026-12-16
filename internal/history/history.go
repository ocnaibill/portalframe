// Package history guarda as entradas no proxy: quem jogou, quando, por
// quanto tempo e por qual endereço, e também as tentativas barradas
// (servidor offline, ban, endereço desconhecido).
//
// Os eventos ficam em history.jsonl (uma linha JSON por evento, só
// acrescentando no fim) e em memória para as buscas do painel. Guarda os
// últimos 90 dias, até 50 mil eventos.
package history

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	OutcomePlayed  = "played"  // entrou e jogou
	OutcomeOffline = "offline" // servidor estava offline
	OutcomeBanned  = "banned"  // barrado por ban
	OutcomeUnknown = "unknown" // endereço sem servidor

	Retention = 90 * 24 * time.Hour
	MaxEvents = 50_000
)

// Event é uma entrada (ou tentativa) no proxy.
type Event struct {
	ID       uint64    `json:"id"`
	Outcome  string    `json:"outcome"`
	Player   string    `json:"player"`
	IP       string    `json:"ip"`
	Host     string    `json:"host"`
	Route    string    `json:"route,omitempty"`
	Started  time.Time `json:"started"`
	Seconds  int64     `json:"seconds,omitempty"` // duração (só "played")
	BytesIn  int64     `json:"bytes_in,omitempty"`
	BytesOut int64     `json:"bytes_out,omitempty"`
	Reason   string    `json:"reason,omitempty"` // motivo do ban, "desconectado pelo painel"...
}

// Store guarda os eventos em memória e no arquivo.
type Store struct {
	mu     sync.Mutex
	path   string
	file   *os.File
	events []Event // em ordem de ID
	next   uint64
	now    func() time.Time
}

// Open carrega o histórico do arquivo (e o cria se não existe).
func Open(path string) (*Store, error) {
	s := &Store{path: path, now: time.Now}
	if err := s.load(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	s.file = f
	return s, nil
}

// NewMemory cria um histórico sem arquivo (testes).
func NewMemory() *Store { return &Store{now: time.Now} }

func (s *Store) load() error {
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	lines := 0
	for sc.Scan() {
		lines++
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.ID == 0 {
			continue // linha quebrada (ex.: desligou no meio da escrita)
		}
		s.events = append(s.events, e)
		s.next = max(s.next, e.ID)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	slices.SortFunc(s.events, func(a, b Event) int { return cmp.Compare(a.ID, b.ID) })
	if s.trim() || lines != len(s.events) {
		return s.rewrite()
	}
	return nil
}

// trim descarta o que passou da retenção ou do limite. Devolve true se mudou.
func (s *Store) trim() bool {
	cut := s.now().Add(-Retention)
	i := 0
	for i < len(s.events) && s.events[i].Started.Before(cut) {
		i++
	}
	if over := len(s.events) - i - MaxEvents; over > 0 {
		i += over
	}
	if i == 0 {
		return false
	}
	s.events = append([]Event(nil), s.events[i:]...)
	return true
}

// rewrite regrava o arquivo só com o que está em memória.
func (s *Store) rewrite() error {
	if s.path == "" {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".history-*.jsonl")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	w := bufio.NewWriter(tmp)
	enc := json.NewEncoder(w)
	for _, e := range s.events {
		if err := enc.Encode(e); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return err
	}
	if s.file != nil {
		s.file.Close()
		s.file, err = os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		return err
	}
	return nil
}

// Record guarda um evento (o ID é preenchido aqui).
func (s *Store) Record(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	e.ID = s.next
	e.Started = e.Started.UTC().Truncate(time.Second)
	s.events = append(s.events, e)
	if s.file != nil {
		if b, err := json.Marshal(e); err == nil {
			s.file.Write(append(b, '\n'))
		}
	}
	// De vez em quando, enxuga o arquivo (10% acima do limite ou 1 vez por dia de folga).
	if len(s.events) > MaxEvents+MaxEvents/10 || (len(s.events) > 0 && s.events[0].Started.Before(s.now().Add(-Retention-24*time.Hour))) {
		if s.trim() {
			s.rewrite()
		}
	}
}

// Close fecha o arquivo.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}

// Filter é uma busca no histórico.
type Filter struct {
	Query   string // parte do nick, do IP ou do endereço
	Route   string
	Outcome string
	Before  uint64 // só eventos com ID menor (paginação)
	Limit   int
}

func (f Filter) match(e *Event) bool {
	if f.Route != "" && e.Route != f.Route {
		return false
	}
	if f.Outcome != "" && e.Outcome != f.Outcome {
		return false
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		if !strings.Contains(strings.ToLower(e.Player), q) && !strings.HasPrefix(e.IP, q) && !strings.Contains(e.Host, q) {
			return false
		}
	}
	return true
}

// Query devolve os eventos mais novos primeiro e o cursor da próxima página (0 = acabou).
func (s *Store) Query(f Filter) ([]Event, uint64) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Event{}
	for i := len(s.events) - 1; i >= 0; i-- {
		e := &s.events[i]
		if f.Before != 0 && e.ID >= f.Before {
			continue
		}
		if !f.match(e) {
			continue
		}
		if len(out) == f.Limit {
			return out, out[len(out)-1].ID
		}
		out = append(out, *e)
	}
	return out, 0
}

// Player é o resumo de um nick no histórico.
type Player struct {
	Player    string    `json:"player"`
	Sessions  int       `json:"sessions"` // vezes que jogou
	Seconds   int64     `json:"seconds"`  // tempo total jogado
	Blocked   int       `json:"blocked"`  // tentativas barradas (offline, ban, desconhecido)
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	LastIP    string    `json:"last_ip"`
	LastRoute string    `json:"last_route,omitempty"`
	IPs       int       `json:"ips"` // quantos IPs diferentes
}

// Players resume o histórico por nick, de quem apareceu mais recentemente.
func (s *Store) Players(query string) []Player {
	q := strings.ToLower(strings.TrimSpace(query))
	s.mu.Lock()
	byName := map[string]*Player{}
	ips := map[string]map[string]bool{}
	for i := range s.events {
		e := &s.events[i]
		if e.Player == "" || e.Player == "?" {
			continue
		}
		key := strings.ToLower(e.Player)
		p, ok := byName[key]
		if !ok {
			p = &Player{Player: e.Player, FirstSeen: e.Started}
			byName[key] = p
			ips[key] = map[string]bool{}
		}
		if e.Outcome == OutcomePlayed {
			p.Sessions++
			p.Seconds += e.Seconds
			p.LastRoute = e.Route
		} else {
			p.Blocked++
		}
		p.Player = e.Player // a grafia mais recente
		p.LastSeen = e.Started.Add(time.Duration(e.Seconds) * time.Second)
		p.LastIP = e.IP
		ips[key][e.IP] = true
	}
	s.mu.Unlock()

	out := make([]Player, 0, len(byName))
	for key, p := range byName {
		if q != "" && !strings.Contains(key, q) && !strings.HasPrefix(p.LastIP, q) {
			continue
		}
		p.IPs = len(ips[key])
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b Player) int { return b.LastSeen.Compare(a.LastSeen) })
	return out
}
