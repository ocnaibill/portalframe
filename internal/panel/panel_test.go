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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ocnaibill/portalframe/internal/auth"
	"github.com/ocnaibill/portalframe/internal/config"
	"github.com/ocnaibill/portalframe/internal/proxy"
)

type fakeProxy struct {
	kicked  []uint64
	reasons []string
}

func (f *fakeProxy) Sessions() []proxy.SessionInfo {
	return []proxy.SessionInfo{{ID: 7, Player: "Steve", Route: "s1", Started: time.Now()}}
}

func (f *fakeProxy) Stats() proxy.Stats {
	return proxy.Stats{Connections: 3, Routes: map[string]proxy.RouteStats{"s1": {Logins: 1, BytesIn: 10, BytesOut: 20}}}
}

func (f *fakeProxy) Changed() <-chan struct{} { return make(chan struct{}) }

func (f *fakeProxy) Kick(id uint64, reason string) bool {
	f.kicked = append(f.kicked, id)
	f.reasons = append(f.reasons, reason)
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
	users, _ := auth.OpenUsers(filepath.Join(filepath.Dir(path), "users.json"))
	if err := users.Create("ana", "lua-cheia-azul-7"); err != nil {
		t.Fatal(err)
	}
	fp := &fakeProxy{}
	p := New(store, fp, users, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(p.Handler())
	t.Cleanup(ts.Close)
	return ts, newClient(), store, fp
}

func newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func login(t *testing.T, c *http.Client, url string) {
	t.Helper()
	if res, out := call(t, c, "POST", url+"/api/login", map[string]string{"username": "ana", "password": "lua-cheia-azul-7"}, false); res.StatusCode != 200 {
		t.Fatalf("login falhou: %d %v", res.StatusCode, out)
	}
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
	if res, _ := call(t, c, "POST", ts.URL+"/api/login", map[string]string{"username": "ana", "password": "errada-errada"}, false); res.StatusCode != 401 {
		t.Fatalf("senha errada deveria dar 401, deu %d", res.StatusCode)
	}
	if res, _ := call(t, c, "POST", ts.URL+"/api/login", map[string]string{"username": "bia", "password": "lua-cheia-azul-7"}, false); res.StatusCode != 401 {
		t.Fatalf("usuário errado deveria dar 401, deu %d", res.StatusCode)
	}
	login(t, c, ts.URL)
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
	login(t, c, ts.URL)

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
	for _, p := range []string{"/", "/app.js", "/style.css", "/portal.gif"} {
		res, err := c.Get(ts.URL + p)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %v %v", p, err, res.StatusCode)
		}
		res.Body.Close()
		if res.Header.Get("Content-Security-Policy") == "" {
			t.Fatalf("%s sem CSP", p)
		}
		if res.Header.Get("Cache-Control") != "no-cache" || res.Header.Get("ETag") == "" {
			t.Fatalf("%s precisa de no-cache e ETag, veio %q %q", p, res.Header.Get("Cache-Control"), res.Header.Get("ETag"))
		}
		// Com o mesmo ETag, responde 304 (não baixa de novo).
		req, _ := http.NewRequest("GET", ts.URL+p, nil)
		req.Header.Set("If-None-Match", res.Header.Get("ETag"))
		res2, _ := c.Do(req)
		res2.Body.Close()
		if res2.StatusCode != 304 {
			t.Fatalf("%s com ETag igual deveria dar 304, deu %d", p, res2.StatusCode)
		}
	}

	// O index aponta para versões dos arquivos, para nunca misturar JS antigo com HTML novo.
	res, _ := c.Get(ts.URL + "/")
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	for _, want := range []string{`src="app.js?v=`, `href="style.css?v=`, `href="portal.gif?v=`, `src="portal.gif?v=`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("index.html sem %s", want)
		}
	}
	if res, _ := c.Get(ts.URL + "/nao-existe.js"); res.StatusCode != 404 {
		t.Fatalf("arquivo inexistente deveria dar 404, deu %d", res.StatusCode)
	}
}

func TestFirstRunSetup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	os.WriteFile(path, nil, 0o600)
	store, _ := config.Open(path)
	users, _ := auth.OpenUsers(filepath.Join(dir, "users.json"))
	p := New(store, &fakeProxy{}, users, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(p.Handler())
	defer ts.Close()
	c := newClient()

	_, sess := call(t, c, "GET", ts.URL+"/api/session", nil, false)
	if sess["setup_required"] != true || p.SetupToken() == "" {
		t.Fatalf("deveria pedir configuração inicial: %v", sess)
	}
	body := map[string]string{"token": "ERRADO", "username": "ana", "password": "lua-cheia-azul-7"}
	if res, _ := call(t, c, "POST", ts.URL+"/api/setup", body, false); res.StatusCode != 401 {
		t.Fatalf("código errado deveria dar 401, deu %d", res.StatusCode)
	}
	body["token"] = strings.ToLower(strings.ReplaceAll(p.SetupToken(), "-", " "))
	if res, out := call(t, c, "POST", ts.URL+"/api/setup", body, false); res.StatusCode != 200 {
		t.Fatalf("setup falhou: %d %v", res.StatusCode, out)
	}
	if res, _ := call(t, c, "GET", ts.URL+"/api/config", nil, false); res.StatusCode != 200 {
		t.Fatal("setup deveria deixar logado")
	}
	// Não dá para rodar o setup de novo.
	if res, _ := call(t, newClient(), "POST", ts.URL+"/api/setup", body, false); res.StatusCode != 409 {
		t.Fatalf("segundo setup deveria dar 409, deu %d", res.StatusCode)
	}
}

func TestLoginLockout(t *testing.T) {
	ts, c, _, _ := setup(t)
	for i := 0; i < 5; i++ {
		call(t, c, "POST", ts.URL+"/api/login", map[string]string{"username": "ana", "password": "chute-errado-" + strconv.Itoa(i)}, false)
	}
	res, out := call(t, c, "POST", ts.URL+"/api/login", map[string]string{"username": "ana", "password": "lua-cheia-azul-7"}, false)
	if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("depois de 5 erros até a senha certa deveria ser bloqueada: %d %v", res.StatusCode, out)
	}
}

func TestTwoFactorFlow(t *testing.T) {
	ts, c, _, _ := setup(t)
	login(t, c, ts.URL)

	_, start := call(t, c, "POST", ts.URL+"/api/account/2fa/start", nil, true)
	secret, _ := start["secret"].(string)
	if secret == "" || !strings.HasPrefix(start["qr"].(string), "data:image/svg+xml;base64,") {
		t.Fatalf("início do 2FA inválido: %v", start)
	}
	if res, _ := call(t, c, "POST", ts.URL+"/api/account/2fa/enable", map[string]string{"code": "000000"}, true); res.StatusCode != 400 {
		t.Fatalf("código errado deveria ser recusado, deu %d", res.StatusCode)
	}
	code, _ := auth.TOTPCode(secret, time.Now())
	if res, out := call(t, c, "POST", ts.URL+"/api/account/2fa/enable", map[string]string{"code": code}, true); res.StatusCode != 200 {
		t.Fatalf("ativar 2FA falhou: %d %v", res.StatusCode, out)
	}

	// Login novo: sem código pede o código; com código de 30 s atrás (ainda válido) entra.
	c2 := newClient()
	res, out := call(t, c2, "POST", ts.URL+"/api/login", map[string]string{"username": "ana", "password": "lua-cheia-azul-7"}, false)
	if res.StatusCode != 401 || out["need_code"] != true {
		t.Fatalf("deveria pedir o código: %d %v", res.StatusCode, out)
	}
	next, _ := auth.TOTPCode(secret, time.Now().Add(30*time.Second))
	if res, out := call(t, c2, "POST", ts.URL+"/api/login", map[string]string{"username": "ana", "password": "lua-cheia-azul-7", "code": next}, false); res.StatusCode != 200 {
		t.Fatalf("login com 2FA falhou: %d %v", res.StatusCode, out)
	}
	// O mesmo código não pode ser reutilizado.
	if res, _ := call(t, newClient(), "POST", ts.URL+"/api/login", map[string]string{"username": "ana", "password": "lua-cheia-azul-7", "code": next}, false); res.StatusCode != 401 {
		t.Fatalf("código reutilizado deveria ser recusado, deu %d", res.StatusCode)
	}
}

func TestAccountManagement(t *testing.T) {
	ts, c, _, _ := setup(t)
	login(t, c, ts.URL)
	other := newClient()
	login(t, other, ts.URL)

	// Trocar a senha derruba as outras sessões, mas não a atual.
	if res, _ := call(t, c, "POST", ts.URL+"/api/account/password", map[string]string{"current": "errada-errada", "new": "nova-senha-longa"}, true); res.StatusCode != 401 {
		t.Fatalf("senha atual errada deveria dar 401, deu %d", res.StatusCode)
	}
	if res, out := call(t, c, "POST", ts.URL+"/api/account/password", map[string]string{"current": "lua-cheia-azul-7", "new": "nova-senha-longa"}, true); res.StatusCode != 200 || out["revoked"].(float64) != 1 {
		t.Fatalf("troca de senha: %d %v", res.StatusCode, out)
	}
	if res, _ := call(t, other, "GET", ts.URL+"/api/config", nil, false); res.StatusCode != 401 {
		t.Fatal("a outra sessão deveria ter caído")
	}
	if res, _ := call(t, c, "GET", ts.URL+"/api/config", nil, false); res.StatusCode != 200 {
		t.Fatal("a sessão atual deveria continuar")
	}

	// Criar e remover usuário; ao remover, as sessões dele caem.
	if res, out := call(t, c, "POST", ts.URL+"/api/users", map[string]string{"username": "bia", "password": "mar-verde-claro-9"}, true); res.StatusCode != 200 {
		t.Fatalf("criar usuário: %d %v", res.StatusCode, out)
	}
	bia := newClient()
	call(t, bia, "POST", ts.URL+"/api/login", map[string]string{"username": "bia", "password": "mar-verde-claro-9"}, false)
	if res, _ := call(t, bia, "DELETE", ts.URL+"/api/users/bia", nil, true); res.StatusCode != 400 {
		t.Fatal("ninguém pode remover a si mesmo")
	}
	if res, _ := call(t, c, "DELETE", ts.URL+"/api/users/bia", nil, true); res.StatusCode != 200 {
		t.Fatalf("remover usuário: %d", res.StatusCode)
	}
	if res, _ := call(t, bia, "GET", ts.URL+"/api/config", nil, false); res.StatusCode != 401 {
		t.Fatal("sessão de usuário removido deveria cair")
	}
}
