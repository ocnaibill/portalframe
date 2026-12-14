package panel

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocnaibill/portalframe/internal/config"
	"github.com/ocnaibill/portalframe/internal/proxy"
)

type fakeProxy struct{ kicked []uint64 }

func (f *fakeProxy) Sessions() []proxy.SessionInfo {
	return []proxy.SessionInfo{{ID: 7, Player: "Steve", Route: "s1", Started: time.Now()}}
}

func (f *fakeProxy) Kick(id uint64) bool {
	f.kicked = append(f.kicked, id)
	return id == 7
}

func setup(t *testing.T) (*httptest.Server, *http.Client, *config.Store, *fakeProxy) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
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
	fp := &fakeProxy{}
	p := New(store, fp, "segredo", "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(p.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return ts, &http.Client{Jar: jar}, store, fp
}

func call(t *testing.T, c *http.Client, method, url string, body any, csrf bool) (*http.Response, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, r)
	req.Header.Set("Content-Type", "application/json")
	if csrf {
		req.Header.Set(csrfHeader, "1")
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func TestLoginRequired(t *testing.T) {
	ts, c, _, _ := setup(t)
	if res, _ := call(t, c, "GET", ts.URL+"/api/config", nil, false); res.StatusCode != 401 {
		t.Fatalf("sem login deveria dar 401, deu %d", res.StatusCode)
	}
	if res, _ := call(t, c, "POST", ts.URL+"/api/login", map[string]string{"password": "errada"}, false); res.StatusCode != 401 {
		t.Fatalf("senha errada deveria dar 401, deu %d", res.StatusCode)
	}
	if res, _ := call(t, c, "POST", ts.URL+"/api/login", map[string]string{"password": "segredo"}, false); res.StatusCode != 200 {
		t.Fatalf("login falhou: %d", res.StatusCode)
	}
	if res, _ := call(t, c, "GET", ts.URL+"/api/config", nil, false); res.StatusCode != 200 {
		t.Fatalf("com login deveria dar 200, deu %d", res.StatusCode)
	}
	call(t, c, "POST", ts.URL+"/api/logout", nil, true)
	if res, _ := call(t, c, "GET", ts.URL+"/api/config", nil, false); res.StatusCode != 401 {
		t.Fatalf("depois do logout deveria dar 401, deu %d", res.StatusCode)
	}
}

func TestEditConfigAndKick(t *testing.T) {
	ts, c, store, fp := setup(t)
	call(t, c, "POST", ts.URL+"/api/login", map[string]string{"password": "segredo"}, false)

	_, got := call(t, c, "GET", ts.URL+"/api/config", nil, false)
	cfg := got["config"].(map[string]any)
	routes := cfg["routes"].([]any)
	cfg["routes"] = append(routes, map[string]any{
		"name": "s2", "hosts": []string{"b.dev"}, "backend": "127.0.0.1:2",
		"offline_motd": "", "offline_kick": "", "proxy_protocol": false,
	})
	body := map[string]any{"revision": got["revision"], "config": cfg}

	// Sem o cabeçalho anti-CSRF é recusado.
	if res, _ := call(t, c, "PUT", ts.URL+"/api/config", body, false); res.StatusCode != 403 {
		t.Fatalf("sem cabeçalho deveria dar 403, deu %d", res.StatusCode)
	}
	if res, out := call(t, c, "PUT", ts.URL+"/api/config", body, true); res.StatusCode != 200 {
		t.Fatalf("aplicar falhou: %d %v", res.StatusCode, out)
	}
	if cur, _ := store.Current(); len(cur.Routes) != 2 || cur.Routes[1].Hosts[0] != "b.dev" {
		t.Fatalf("config não mudou: %+v", cur.Routes)
	}
	// Mesma revisão de novo = conflito.
	if res, _ := call(t, c, "PUT", ts.URL+"/api/config", body, true); res.StatusCode != 409 {
		t.Fatalf("revisão velha deveria dar 409, deu %d", res.StatusCode)
	}

	// Config inválida volta 400 com detalhes.
	_, got = call(t, c, "GET", ts.URL+"/api/config", nil, false)
	cfg = got["config"].(map[string]any)
	cfg["routes"].([]any)[0].(map[string]any)["backend"] = "sem-porta"
	res, out := call(t, c, "PUT", ts.URL+"/api/config", map[string]any{"revision": got["revision"], "config": cfg}, true)
	if res.StatusCode != 400 || out["details"] == nil {
		t.Fatalf("esperava 400 com detalhes, veio %d %v", res.StatusCode, out)
	}

	// Visão geral mostra o servidor offline e o jogador na rota certa.
	_, ov := call(t, c, "GET", ts.URL+"/api/overview", nil, false)
	r0 := ov["routes"].([]any)[0].(map[string]any)
	if r0["online"] != false || r0["error"] == "" || len(r0["players"].([]any)) != 1 {
		t.Fatalf("overview inesperado: %v", r0)
	}

	if res, _ := call(t, c, "DELETE", ts.URL+"/api/sessions/7", nil, true); res.StatusCode != 200 || len(fp.kicked) != 1 {
		t.Fatalf("kick falhou: %d", res.StatusCode)
	}
	if res, _ := call(t, c, "DELETE", ts.URL+"/api/sessions/99", nil, true); res.StatusCode != 404 {
		t.Fatalf("kick de sessão inexistente deveria dar 404, deu %d", res.StatusCode)
	}
}

func TestStaticFiles(t *testing.T) {
	ts, c, _, _ := setup(t)
	for _, p := range []string{"/", "/app.js", "/style.css", "/favicon.svg"} {
		res, err := c.Get(ts.URL + p)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %v %v", p, err, res.StatusCode)
		}
		if res.Header.Get("Content-Security-Policy") == "" {
			t.Fatalf("%s sem CSP", p)
		}
		res.Body.Close()
	}
}
