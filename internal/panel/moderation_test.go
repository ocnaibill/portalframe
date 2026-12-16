package panel

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocnaibill/portalframe/internal/history"
)

func TestBansAPI(t *testing.T) {
	ts, c, _, fp := setup(t)
	login(t, c, ts.URL)

	// Ban do nick que está online (Steve, sessão 7): derruba na hora.
	res, out := call(t, c, "POST", ts.URL+"/api/bans", map[string]any{"kind": "nick", "value": "steve", "reason": "grief", "minutes": 60}, true)
	if res.StatusCode != 200 || out["kicked"].(float64) != 1 {
		t.Fatalf("criar ban: %d %v", res.StatusCode, out)
	}
	if len(fp.kicked) != 1 || fp.kicked[0] != 7 || !strings.Contains(fp.reasons[0], "banido") {
		t.Fatalf("kick: %v %v", fp.kicked, fp.reasons)
	}
	ban := out["ban"].(map[string]any)
	if ban["created_by"] != "ana" || ban["expires_at"] == nil {
		t.Fatalf("ban: %v", ban)
	}

	if res, out := call(t, c, "POST", ts.URL+"/api/bans", map[string]any{"kind": "nick", "value": "STEVE"}, true); res.StatusCode != 409 {
		t.Fatalf("duplicado: %d %v", res.StatusCode, out)
	}
	if res, out := call(t, c, "POST", ts.URL+"/api/bans", map[string]any{"kind": "ip", "value": "1.2.3"}, true); res.StatusCode != 400 || !strings.HasPrefix(out["error"].(string), "IP ou faixa") {
		t.Fatalf("IP inválido: %d %v", res.StatusCode, out)
	}
	if res, _ := call(t, c, "POST", ts.URL+"/api/bans", map[string]any{"kind": "ip", "value": "203.0.113.0/24"}, false); res.StatusCode != 403 {
		t.Fatalf("sem cabeçalho CSRF: %d", res.StatusCode)
	}

	_, out = call(t, c, "GET", ts.URL+"/api/bans", nil, false)
	if list := out["bans"].([]any); len(list) != 1 {
		t.Fatalf("lista: %v", list)
	}
	id := ban["id"].(string)
	if res, _ := call(t, c, "DELETE", ts.URL+"/api/bans/"+id, nil, true); res.StatusCode != 200 {
		t.Fatalf("remover: %d", res.StatusCode)
	}
	if res, _ := call(t, c, "DELETE", ts.URL+"/api/bans/"+id, nil, true); res.StatusCode != 404 {
		t.Fatalf("remover de novo: %d", res.StatusCode)
	}
}

func TestHistoryAPI(t *testing.T) {
	p, _ := newTestPanel(t)
	h := history.NewMemory()
	p.SetModeration(p.bans, h)
	now := time.Now()
	for i, name := range []string{"Steve", "Alex", "Steve"} {
		h.Record(history.Event{Outcome: history.OutcomePlayed, Player: name, IP: "192.0.2.1", Route: "s1", Started: now.Add(time.Duration(i) * time.Minute), Seconds: 60})
	}
	h.Record(history.Event{Outcome: history.OutcomeOffline, Player: "Alex", IP: "192.0.2.2", Route: "s1", Started: now.Add(5 * time.Minute)})
	ts := httptest.NewServer(p.Handler())
	t.Cleanup(ts.Close)
	c := newClient()
	if res, _ := call(t, c, "GET", ts.URL+"/api/history", nil, false); res.StatusCode != 401 {
		t.Fatalf("sem login: %d", res.StatusCode)
	}
	login(t, c, ts.URL)

	_, out := call(t, c, "GET", ts.URL+"/api/history?limit=2", nil, false)
	evs := out["events"].([]any)
	if len(evs) != 2 || evs[0].(map[string]any)["outcome"] != "offline" || out["next"].(float64) == 0 {
		t.Fatalf("página 1: %v", out)
	}
	_, out = call(t, c, "GET", ts.URL+"/api/history?q=steve&outcome=played", nil, false)
	if evs := out["events"].([]any); len(evs) != 2 {
		t.Fatalf("filtro: %v", out)
	}
	_, out = call(t, c, "GET", ts.URL+"/api/history/players", nil, false)
	players := out["players"].([]any)
	first := players[0].(map[string]any)
	if len(players) != 2 || first["player"] != "Alex" || first["sessions"].(float64) != 1 || first["blocked"].(float64) != 1 {
		t.Fatalf("jogadores: %v", players)
	}
}
