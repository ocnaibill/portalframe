package panel

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocnaibill/portalframe/internal/auth"
	"github.com/ocnaibill/portalframe/internal/config"
)

func newTestPanel(t *testing.T) (*Panel, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	os.WriteFile(path, []byte(`
routes:
  - name: s1
    hosts: [a.dev]
    backend: 127.0.0.1:1
`), 0o600)
	store, err := config.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	users, _ := auth.OpenUsers(filepath.Join(dir, "users.json"))
	users.Create("ana", "lua-cheia-azul-7")
	return New(store, &fakeProxy{}, users, "test", slog.New(slog.NewTextHandler(io.Discard, nil))), dir
}

func TestMetricsSamplesAndPersists(t *testing.T) {
	p, dir := newTestPanel(t)
	file := filepath.Join(dir, "metrics.json")
	p.SetMetricsFile(file)

	t0 := time.Unix(1_800_000_000, 0) // múltiplo de 1 h: as duas amostras caem no mesmo intervalo de 5 min
	p.sample(context.Background(), t0)
	p.sample(context.Background(), t0.Add(sampleEvery))

	fine, mid := p.metrics.tiers["1h"].Points, p.metrics.tiers["24h"].Points
	if len(fine) != 2 || len(mid) != 1 {
		t.Fatalf("pontos: 1h=%d 24h=%d", len(fine), len(mid))
	}
	// Os contadores do fakeProxy não mudam: só a primeira amostra conta a entrada.
	if fine[0].Logins != 1 || fine[1].Logins != 0 {
		t.Fatalf("entradas por amostra: %d e %d", fine[0].Logins, fine[1].Logins)
	}
	r := mid[0].Routes["s1"]
	if mid[0].Players != 1 || r.Players != 1 || r.Logins != 1 || r.In != 10 || r.Out != 20 || r.Checks != 2 || r.Up != 0 {
		t.Fatalf("intervalo de 5 min: %+v / %+v", mid[0], r)
	}

	if err := p.metrics.save(); err != nil {
		t.Fatal(err)
	}
	p2, _ := newTestPanel(t)
	p2.SetMetricsFile(file)
	if got := p2.metrics.tiers["24h"].Points; len(got) != 1 || got[0].Routes["s1"].Logins != 1 {
		t.Fatalf("histórico não voltou do arquivo: %+v", got)
	}
	if len(p2.metrics.tiers["1h"].Points) != 0 {
		t.Fatal("a resolução de 10 s não deveria ser salva")
	}
}

func TestTierDropsOldPoints(t *testing.T) {
	tr := &tier{Step: 10, Keep: 3}
	for i := int64(0); i < 5; i++ {
		tr.add(1000+i*10, &point{Logins: 1})
	}
	tr.add(2000, &point{Logins: 1}) // depois de um buraco (proxy desligado)
	if len(tr.Points) != 1 || tr.Points[0].T != 2000 {
		t.Fatalf("pontos: %+v", tr.Points)
	}
}

func TestMetricsAndEventsAPI(t *testing.T) {
	p, _ := newTestPanel(t)
	p.sample(context.Background(), time.Now())
	ts := httptest.NewServer(p.Handler())
	defer ts.Close()
	c := newClient()
	login(t, c, ts.URL)

	res, out := call(t, c, "GET", ts.URL+"/api/metrics?range=24h", nil, false)
	if res.StatusCode != 200 || out["range"] != "24h" || len(out["points"].([]any)) != 1 {
		t.Fatalf("metrics: %d %v", res.StatusCode, out)
	}

	// O primeiro evento chega na hora, com os jogadores.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	ev, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Body.Close()
	if ct := ev.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type %q", ct)
	}
	sc := bufio.NewScanner(ev.Body)
	sc.Buffer(nil, 1<<20)
	var event string
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			event = v
		}
		if v, ok := strings.CutPrefix(line, "data: "); ok {
			var o struct {
				Sessions []struct{ Player string } `json:"sessions"`
			}
			if err := json.Unmarshal([]byte(v), &o); err != nil {
				t.Fatal(err)
			}
			if event != "overview" || len(o.Sessions) != 1 || o.Sessions[0].Player != "Steve" {
				t.Fatalf("evento %q: %s", event, v)
			}
			return
		}
	}
	t.Fatalf("nenhum evento: %v", sc.Err())
}

func TestEventsRequireLogin(t *testing.T) {
	p, _ := newTestPanel(t)
	ts := httptest.NewServer(p.Handler())
	defer ts.Close()
	res, err := http.Get(ts.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", res.StatusCode)
	}
}
