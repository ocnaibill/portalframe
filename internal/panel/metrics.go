package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ocnaibill/portalframe/internal/proxy"
)

// Métricas: a cada 10 s o painel anota quantos jogadores há em cada servidor,
// quantos entraram, o tráfego, as conexões recusadas e se o servidor
// respondeu (e com que latência). Guarda em três resoluções:
//
//	10 s durante 1 hora, 5 min durante 24 horas e 1 hora durante 7 dias.
//
// As duas últimas vão para metrics.json (ao lado de users.json) a cada
// 5 minutos e ao desligar, para o histórico sobreviver a uma atualização.

const (
	sampleEvery = 10 * time.Second
	saveEvery   = 5 * time.Minute
)

// routePoint é um servidor dentro de um intervalo.
type routePoint struct {
	Players int     `json:"players"` // pico de jogadores pelo proxy
	Logins  int64   `json:"logins"`  // quantos entraram
	Offline int64   `json:"offline"` // tentativas com ele offline
	In      int64   `json:"in"`      // bytes recebidos dos jogadores
	Out     int64   `json:"out"`     // bytes enviados aos jogadores
	Checks  int     `json:"checks"`  // quantas vezes o status foi consultado
	Up      int     `json:"up"`      // ... e em quantas ele respondeu
	LatSum  float64 `json:"lat_sum"` // soma das latências (ms) das respostas
}

// point é um intervalo de tempo (10 s, 5 min ou 1 h).
type point struct {
	T        int64                  `json:"t"`       // início do intervalo (unix, segundos)
	Players  int                    `json:"players"` // pico do total de jogadores
	Logins   int64                  `json:"logins"`
	Pings    int64                  `json:"pings"`
	Rejected int64                  `json:"rejected"` // limite por IP, endereço desconhecido, inválidas, bans
	In       int64                  `json:"in"`
	Out      int64                  `json:"out"`
	Routes   map[string]*routePoint `json:"routes"`
}

func (p *point) merge(o *point) {
	p.Players = max(p.Players, o.Players)
	p.Logins += o.Logins
	p.Pings += o.Pings
	p.Rejected += o.Rejected
	p.In += o.In
	p.Out += o.Out
	if p.Routes == nil {
		p.Routes = map[string]*routePoint{}
	}
	for name, r := range o.Routes {
		q, ok := p.Routes[name]
		if !ok {
			q = &routePoint{}
			p.Routes[name] = q
		}
		q.Players = max(q.Players, r.Players)
		q.Logins += r.Logins
		q.Offline += r.Offline
		q.In += r.In
		q.Out += r.Out
		q.Checks += r.Checks
		q.Up += r.Up
		q.LatSum += r.LatSum
	}
}

// tier guarda os últimos Keep intervalos de Step segundos.
type tier struct {
	Step   int64   `json:"step"`
	Keep   int     `json:"keep"`
	Points []point `json:"points"`
}

func (t *tier) add(at int64, sample *point) {
	start := at - at%t.Step
	if n := len(t.Points); n > 0 && t.Points[n-1].T == start {
		t.Points[n-1].merge(sample)
		return
	}
	p := point{T: start}
	p.merge(sample)
	t.Points = append(t.Points, p)
	// Descarta o que saiu da janela (contando pelo tempo, não pela
	// quantidade, para buracos de quando o proxy esteve desligado).
	cut := start - t.Step*int64(t.Keep)
	i := 0
	for i < len(t.Points) && t.Points[i].T <= cut {
		i++
	}
	if i > 0 {
		t.Points = append(t.Points[:0:0], t.Points[i:]...)
	}
}

type metrics struct {
	mu    sync.Mutex
	tiers map[string]*tier // "1h", "24h", "7d"
	last  proxy.Stats
	path  string
}

func newMetrics() *metrics {
	return &metrics{tiers: map[string]*tier{
		"1h":  {Step: 10, Keep: 360},
		"24h": {Step: 300, Keep: 288},
		"7d":  {Step: 3600, Keep: 168},
	}}
}

// SetMetricsFile define onde o histórico de métricas é guardado e carrega
// o que já existir lá.
func (p *Panel) SetMetricsFile(path string) {
	m := p.metrics
	m.mu.Lock()
	defer m.mu.Unlock()
	m.path = path
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var saved map[string]*tier
	if err := json.Unmarshal(b, &saved); err != nil {
		p.log.Warn("métricas: arquivo ilegível, começando do zero", "file", path, "err", err)
		return
	}
	for name, t := range saved {
		if cur, ok := m.tiers[name]; ok && t != nil && t.Step == cur.Step {
			cur.Points = t.Points
		}
	}
}

func (m *metrics) save() error {
	m.mu.Lock()
	if m.path == "" {
		m.mu.Unlock()
		return nil
	}
	b, err := json.Marshal(map[string]*tier{"24h": m.tiers["24h"], "7d": m.tiers["7d"]})
	path := m.path
	m.mu.Unlock()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".metrics-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// collect anota uma amostra a cada sampleEvery até ctx acabar.
func (p *Panel) collect(ctx context.Context) {
	p.metrics.mu.Lock()
	p.metrics.last = p.proxy.Stats()
	p.metrics.mu.Unlock()

	sample := time.NewTicker(sampleEvery)
	save := time.NewTicker(saveEvery)
	defer sample.Stop()
	defer save.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := p.metrics.save(); err != nil {
				p.log.Warn("métricas: não consegui salvar", "err", err)
			}
			return
		case now := <-sample.C:
			p.sample(ctx, now)
		case <-save.C:
			if err := p.metrics.save(); err != nil {
				p.log.Warn("métricas: não consegui salvar", "err", err)
			}
		}
	}
}

// sample mede o momento atual e soma nas três resoluções.
func (p *Panel) sample(ctx context.Context, now time.Time) {
	cfg, _ := p.store.Current()
	sessions := p.proxy.Sessions()
	st := p.proxy.Stats()

	pt := &point{Players: len(sessions), Routes: map[string]*routePoint{}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, rt := range cfg.Routes {
		rp := &routePoint{Checks: 1}
		for _, s := range sessions {
			if s.Route == rt.Name {
				rp.Players++
			}
		}
		pt.Routes[rt.Name] = rp
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, err := p.status.get(ctx, rt.Backend, rt.Hosts[0])
			if err == nil {
				mu.Lock()
				rp.Up = 1
				rp.LatSum = float64(status.LatencyMS)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	m := p.metrics
	m.mu.Lock()
	defer m.mu.Unlock()
	// Os contadores só crescem; a diferença para a última amostra é o que
	// aconteceu nesses 10 s.
	delta := func(a, b int64) int64 { return max(0, a-b) }
	for name, rp := range pt.Routes {
		cur, prev := st.Routes[name], m.last.Routes[name]
		rp.Logins = delta(cur.Logins, prev.Logins)
		rp.Offline = delta(cur.Offline, prev.Offline)
		rp.In = delta(cur.BytesIn, prev.BytesIn)
		rp.Out = delta(cur.BytesOut, prev.BytesOut)
		pt.Logins += rp.Logins
		pt.In += rp.In
		pt.Out += rp.Out
	}
	for name, cur := range st.Routes {
		pt.Pings += delta(cur.Pings, m.last.Routes[name].Pings)
	}
	rejected := func(s proxy.Stats) int64 { return s.RateLimited + s.UnknownHost + s.Invalid + s.Banned }
	pt.Rejected = delta(rejected(st), rejected(m.last))
	m.last = st

	at := now.Unix()
	for _, t := range m.tiers {
		t.add(at, pt)
	}
}

func (p *Panel) handleMetrics(w http.ResponseWriter, r *http.Request) {
	rng := r.URL.Query().Get("range")
	m := p.metrics
	m.mu.Lock()
	t, ok := m.tiers[rng]
	if !ok {
		rng, t = "1h", m.tiers["1h"]
	}
	points := append([]point{}, t.Points...) // nunca null no JSON
	step, keep := t.Step, t.Keep
	m.mu.Unlock()

	cfg, _ := p.store.Current()
	routes := make([]string, len(cfg.Routes))
	for i, rt := range cfg.Routes {
		routes[i] = rt.Name
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"range":   rng,
		"step":    step,
		"span":    step * int64(keep),
		"now":     time.Now().Unix(),
		"started": p.started.Unix(),
		"routes":  routes,
		"points":  points,
		"totals":  p.proxy.Stats(),
	})
}
