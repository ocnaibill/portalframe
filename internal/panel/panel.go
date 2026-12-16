// Package panel é o painel web do portalframe: editar servidores e
// configurações, aplicar na hora e ver quem está jogando.
package panel

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ocnaibill/portalframe/internal/auth"
	"github.com/ocnaibill/portalframe/internal/bans"
	"github.com/ocnaibill/portalframe/internal/config"
	"github.com/ocnaibill/portalframe/internal/history"
	"github.com/ocnaibill/portalframe/internal/protocol"
	"github.com/ocnaibill/portalframe/internal/proxy"
)

//go:embed web
var webFS embed.FS

const (
	cookieName   = "portalframe_session"
	csrfHeader   = "X-Portalframe"
	statusTTL    = 3 * time.Second
	statusLimit  = 2 * time.Second
	maxBodyBytes = 1 << 20
)

// Proxy é o que o painel precisa do proxy.
type Proxy interface {
	Sessions() []proxy.SessionInfo
	Kick(id uint64, reason string) bool
	Stats() proxy.Stats
	Changed() <-chan struct{} // fecha quando alguém entra ou sai
}

type Panel struct {
	store   *config.Store
	proxy   Proxy
	version string
	started time.Time
	log     *slog.Logger

	users    *auth.Users
	sessions *auth.Sessions
	throttle *auth.Throttle
	totp     *auth.TOTPGuard

	mu          sync.Mutex
	setupToken  string            // código para criar o primeiro usuário (vazio se já existe usuário)
	pendingTOTP map[string]string // usuário -> segredo aguardando confirmação

	status  *statusCache
	skins   *skinCache
	metrics *metrics
	bans    *bans.List
	history *history.Store
}

func New(store *config.Store, p Proxy, users *auth.Users, version string, log *slog.Logger) *Panel {
	pn := &Panel{
		store:       store,
		proxy:       p,
		version:     version,
		started:     time.Now(),
		log:         log,
		users:       users,
		sessions:    auth.NewSessions(),
		throttle:    auth.NewThrottle(),
		totp:        auth.NewTOTPGuard(),
		pendingTOTP: map[string]string{},
		status:      newStatusCache(),
		skins:       newSkinCache(log),
		metrics:     newMetrics(),
		bans:        bans.NewMemory(),
		history:     history.NewMemory(),
	}
	if users.Count() == 0 {
		pn.setupToken = newSetupToken()
	}
	return pn
}

// SetupToken devolve o código de configuração inicial, ou "" se já existe usuário.
func (p *Panel) SetupToken() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.setupToken
}

// Handler devolve o http.Handler do painel.
func (p *Panel) Handler() http.Handler {
	root, _ := fs.Sub(webFS, "web")
	static, err := loadStatic(root)
	if err != nil {
		panic(err) // arquivos embutidos no binário: só falha se o build estiver quebrado
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", static)

	// sem login
	mux.HandleFunc("GET /api/session", p.handleSession)
	mux.HandleFunc("POST /api/setup", p.handleSetup)
	mux.HandleFunc("POST /api/login", p.handleLogin)
	mux.HandleFunc("POST /api/logout", p.handleLogout)

	// proxy
	mux.Handle("GET /api/config", p.auth(p.handleGetConfig))
	mux.Handle("PUT /api/config", p.auth(p.handlePutConfig))
	mux.Handle("GET /api/overview", p.auth(p.handleOverview))
	mux.Handle("GET /api/events", p.auth(p.handleEvents))
	mux.Handle("GET /api/metrics", p.auth(p.handleMetrics))
	mux.Handle("DELETE /api/sessions/{id}", p.auth(p.handleKick))
	mux.Handle("POST /api/test-backend", p.auth(p.handleTestBackend))
	mux.Handle("GET /api/skins/{name}", p.auth(p.handleSkin))
	mux.Handle("GET /api/bans", p.auth(p.handleListBans))
	mux.Handle("POST /api/bans", p.auth(p.handleCreateBan))
	mux.Handle("DELETE /api/bans/{id}", p.auth(p.handleDeleteBan))
	mux.Handle("GET /api/history", p.auth(p.handleHistory))
	mux.Handle("GET /api/history/players", p.auth(p.handleHistoryPlayers))

	// conta e usuários
	mux.Handle("GET /api/account", p.auth(p.handleAccount))
	mux.Handle("POST /api/account/password", p.auth(p.handleChangePassword))
	mux.Handle("POST /api/account/2fa/start", p.auth(p.handleTOTPStart))
	mux.Handle("POST /api/account/2fa/enable", p.auth(p.handleTOTPEnable))
	mux.Handle("POST /api/account/2fa/disable", p.auth(p.handleTOTPDisable))
	mux.Handle("DELETE /api/account/sessions/{id}", p.auth(p.handleRevokeSession))
	mux.Handle("POST /api/account/sessions/revoke-others", p.auth(p.handleRevokeOthers))
	mux.Handle("POST /api/users", p.auth(p.handleCreateUser))
	mux.Handle("DELETE /api/users/{name}", p.auth(p.handleDeleteUser))
	return securityHeaders(mux)
}

// Serve roda o painel em addr até ctx ser cancelado.
func (p *Panel) Serve(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           p.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		p.collect(ctx)
	}()
	defer func() { <-collected }() // espera as métricas serem salvas
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// ---- configuração ----

type configPayload struct {
	Revision uint64         `json:"revision"`
	Config   *config.Config `json:"config"`
	Path     string         `json:"path,omitempty"`
}

func (p *Panel) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, rev := p.store.Current()
	writeJSON(w, http.StatusOK, configPayload{Revision: rev, Config: cfg, Path: p.store.Path()})
}

func (p *Panel) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var body configPayload
	if !decode(w, r, &body) {
		return
	}
	if body.Config == nil {
		writeError(w, http.StatusBadRequest, "Configuração vazia.")
		return
	}
	before, _ := p.store.Current()
	rev, err := p.store.Update(body.Revision, body.Config)
	switch {
	case errors.Is(err, config.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "A configuração tem problemas:",
			"details": strings.Split(err.Error(), "\n"),
		})
		return
	}
	cfg, _ := p.store.Current()
	p.log.Info("painel: configuração aplicada", "ip", clientIP(r), "rotas", len(cfg.Routes))
	resp := map[string]any{"revision": rev}
	if cfg.Listen != before.Listen {
		resp["warning"] = "A porta pública (listen) só muda depois de reiniciar o portalframe."
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- visão geral ----

type routeOverview struct {
	Name    string                 `json:"name"`
	Hosts   []string               `json:"hosts"`
	Backend string                 `json:"backend"`
	Online  bool                   `json:"online"`
	Status  *protocol.ServerStatus `json:"status,omitempty"`
	Error   string                 `json:"error,omitempty"`
	Players []proxy.SessionInfo    `json:"players"`
}

func (p *Panel) handleOverview(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, p.overview(r.Context()))
}

// overview é o estado ao vivo: servidores (com status) e jogadores.
func (p *Panel) overview(ctx context.Context) map[string]any {
	cfg, rev := p.store.Current()
	sessions := p.proxy.Sessions()

	routes := make([]routeOverview, len(cfg.Routes))
	var wg sync.WaitGroup
	for i, rt := range cfg.Routes {
		routes[i] = routeOverview{Name: rt.Name, Hosts: rt.Hosts, Backend: rt.Backend, Players: []proxy.SessionInfo{}}
		for _, s := range sessions {
			if s.Route == rt.Name {
				routes[i].Players = append(routes[i].Players, s)
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := p.status.get(ctx, rt.Backend, rt.Hosts[0])
			routes[i].Online = err == nil
			routes[i].Status = st
			if err != nil {
				routes[i].Error = friendlyDialError(err)
			}
		}()
	}
	wg.Wait()

	return map[string]any{
		"revision": rev,
		"version":  p.version,
		"listen":   cfg.Listen,
		"uptime":   int(time.Since(p.started).Seconds()),
		"routes":   routes,
		"sessions": sessions,
	}
}

func (p *Panel) handleKick(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "ID inválido.")
		return
	}
	if !p.proxy.Kick(id, "desconectado pelo painel por "+sessionFrom(r).Username) {
		writeError(w, http.StatusNotFound, "Esse jogador já saiu.")
		return
	}
	p.log.Info("painel: jogador desconectado", "ip", clientIP(r), "session", id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *Panel) handleTestBackend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Backend string `json:"backend"`
		Host    string `json:"host"`
	}
	if !decode(w, r, &body) {
		return
	}
	if _, _, err := net.SplitHostPort(strings.TrimSpace(body.Backend)); err != nil {
		writeError(w, http.StatusBadRequest, "Use o formato ip:porta.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), statusLimit)
	defer cancel()
	st, err := protocol.QueryStatus(ctx, strings.TrimSpace(body.Backend), config.NormalizeHost(body.Host))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"online": false, "error": friendlyDialError(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"online": true, "status": st})
}

// ---- cache de status dos servidores ----

type statusEntry struct {
	at  time.Time
	st  *protocol.ServerStatus
	err error
}

type statusCache struct {
	mu sync.Mutex
	m  map[string]statusEntry
}

func newStatusCache() *statusCache { return &statusCache{m: map[string]statusEntry{}} }

// expire faz a próxima consulta ir ao servidor (ex.: alguém acabou de entrar
// e a contagem de jogadores dele mudou).
func (c *statusCache) expire() {
	c.mu.Lock()
	clear(c.m)
	c.mu.Unlock()
}

// get consulta o servidor no máximo a cada statusTTL, para várias abas
// abertas no painel não ficarem pingando o servidor sem parar.
func (c *statusCache) get(ctx context.Context, backend, host string) (*protocol.ServerStatus, error) {
	key := backend + "|" + host
	c.mu.Lock()
	e, ok := c.m[key]
	c.mu.Unlock()
	if ok && time.Since(e.at) < statusTTL {
		return e.st, e.err
	}
	ctx, cancel := context.WithTimeout(ctx, statusLimit)
	defer cancel()
	st, err := protocol.QueryStatus(ctx, backend, host)
	c.mu.Lock()
	c.m[key] = statusEntry{at: time.Now(), st: st, err: err}
	c.mu.Unlock()
	return st, err
}

func friendlyDialError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "connection refused"):
		return "Conexão recusada (servidor desligado ou porta errada)."
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"):
		return "Sem resposta (tempo esgotado)."
	case strings.Contains(msg, "no route to host"), strings.Contains(msg, "host is unreachable"):
		return "Endereço inalcançável."
	case strings.Contains(msg, "no such host"):
		return "Endereço não encontrado."
	}
	return msg
}

// ---- utilitários ----

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "Dados inválidos: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
