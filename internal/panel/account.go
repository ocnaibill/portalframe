package panel

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/ocnaibill/portalframe/internal/auth"
)

type ctxKey struct{}

// sessionFrom devolve a sessão da requisição (posta pelo middleware auth).
func sessionFrom(r *http.Request) auth.Session {
	s, _ := r.Context().Value(ctxKey{}).(auth.Session)
	return s
}

func newSetupToken() string {
	b := make([]byte, 10)
	rand.Read(b)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return s[:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// normalizeSetupToken ignora maiúsculas, espaços e hífens ao comparar.
func normalizeSetupToken(s string) string {
	return strings.NewReplacer(" ", "", "-", "").Replace(strings.ToUpper(strings.TrimSpace(s)))
}

// auth exige uma sessão válida de um usuário que ainda existe. Requisições
// que mudam algo também precisam do cabeçalho X-Portalframe, que um site de
// terceiros não consegue mandar (junto com o cookie SameSite=Strict).
func (p *Panel) auth(fn http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		var sess auth.Session
		ok := false
		if err == nil {
			sess, ok = p.sessions.Validate(c.Value)
			if ok {
				if _, exists := p.users.Get(sess.Username); !exists {
					p.sessions.Revoke(c.Value)
					ok = false
				}
			}
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "Faça login.")
			return
		}
		if r.Method != http.MethodGet && r.Header.Get(csrfHeader) != "1" {
			writeError(w, http.StatusForbidden, "Requisição sem o cabeçalho do painel.")
			return
		}
		fn(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, sess)))
	})
}

func (p *Panel) startSession(w http.ResponseWriter, r *http.Request, username string) {
	token, _ := p.sessions.Create(username, clientIP(r), r.UserAgent())
	p.users.TouchLogin(username)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil,
		MaxAge: int(auth.SessionMax.Seconds()),
	})
}

func lockedOut(w http.ResponseWriter, wait time.Duration) {
	secs := int(math.Ceil(wait.Seconds()))
	w.Header().Set("Retry-After", fmt.Sprint(secs))
	writeJSON(w, http.StatusTooManyRequests, map[string]any{
		"error":       fmt.Sprintf("Muitas tentativas erradas. Tente de novo em %s.", humanWait(secs)),
		"retry_after": secs,
	})
}

func humanWait(secs int) string {
	if secs < 60 {
		return fmt.Sprintf("%d s", secs)
	}
	return fmt.Sprintf("%d min", (secs+59)/60)
}

// ---- sessão, configuração inicial, login ----

func (p *Panel) handleSession(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{"authenticated": false, "setup_required": p.users.Count() == 0}
	if c, err := r.Cookie(cookieName); err == nil {
		if sess, ok := p.sessions.Validate(c.Value); ok {
			if u, exists := p.users.Get(sess.Username); exists {
				resp["authenticated"] = true
				resp["user"] = map[string]any{"username": u.Username, "totp": u.HasTOTP()}
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (p *Panel) handleSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	ipKey := "ip:" + clientIP(r)
	if wait := p.throttle.Check(ipKey); wait > 0 {
		lockedOut(w, wait)
		return
	}
	if p.users.Count() > 0 {
		writeError(w, http.StatusConflict, "O painel já foi configurado. Faça login.")
		return
	}
	p.mu.Lock()
	want := p.setupToken
	p.mu.Unlock()
	if want == "" { // usuários foram apagados com o portalframe rodando
		writeError(w, http.StatusConflict, "Reinicie o portalframe para gerar um código de configuração novo.")
		return
	}
	if subtle.ConstantTimeCompare([]byte(normalizeSetupToken(body.Token)), []byte(normalizeSetupToken(want))) != 1 {
		p.throttle.Fail(ipKey)
		p.log.Warn("painel: código de configuração errado", "ip", clientIP(r))
		writeError(w, http.StatusUnauthorized, "Código de configuração incorreto. Ele aparece no log do portalframe.")
		return
	}
	if err := p.users.Create(body.Username, body.Password); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	p.mu.Lock()
	p.setupToken = ""
	p.mu.Unlock()
	p.throttle.Success(ipKey)
	username := auth.NormalizeUsername(body.Username)
	p.log.Info("painel: primeiro usuário criado", "user", username, "ip", clientIP(r))
	p.startSession(w, r, username)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *Panel) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decode(w, r, &body) {
		return
	}
	username := auth.NormalizeUsername(body.Username)
	ip := clientIP(r)
	keys := []string{"ip:" + ip, "user:" + username}
	if wait := p.throttle.Check(keys...); wait > 0 {
		p.log.Warn("painel: login bloqueado por excesso de tentativas", "user", username, "ip", ip)
		lockedOut(w, wait)
		return
	}
	u, ok := p.users.Authenticate(username, body.Password)
	if !ok {
		p.throttle.Fail(keys...)
		p.log.Warn("painel: login falhou", "user", username, "ip", ip)
		writeError(w, http.StatusUnauthorized, "Usuário ou senha incorretos.")
		return
	}
	if u.HasTOTP() {
		if strings.TrimSpace(body.Code) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Digite o código do app autenticador.", "need_code": true})
			return
		}
		if !p.totp.Verify(u.Username, u.TOTPSecret, body.Code) {
			p.throttle.Fail(keys...)
			p.log.Warn("painel: código 2FA errado", "user", username, "ip", ip)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Código incorreto ou já usado.", "need_code": true})
			return
		}
	}
	p.throttle.Success(keys...)
	p.startSession(w, r, u.Username)
	p.log.Info("painel: login", "user", u.Username, "ip", ip, "2fa", u.HasTOTP())
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *Panel) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		p.sessions.Revoke(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- conta ----

type sessionView struct {
	auth.Session
	Current bool `json:"current"`
}

type userView struct {
	Username  string    `json:"username"`
	TOTP      bool      `json:"totp"`
	CreatedAt time.Time `json:"created_at"`
	LastLogin time.Time `json:"last_login,omitzero"`
}

func (p *Panel) handleAccount(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	u, _ := p.users.Get(me.Username)
	var sessions []sessionView
	for _, s := range p.sessions.ListUser(me.Username) {
		sessions = append(sessions, sessionView{Session: s, Current: s.ID == me.ID})
	}
	var users []userView
	for _, x := range p.users.List() {
		users = append(users, userView{Username: x.Username, TOTP: x.HasTOTP(), CreatedAt: x.CreatedAt, LastLogin: x.LastLogin})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":     u.Username,
		"totp":         u.HasTOTP(),
		"sessions":     sessions,
		"users":        users,
		"min_password": auth.MinPasswordLen,
	})
}

// confirmPassword confere a senha atual do usuário logado, com o mesmo
// bloqueio por excesso de erros do login.
func (p *Panel) confirmPassword(w http.ResponseWriter, r *http.Request, username, password string) bool {
	keys := []string{"ip:" + clientIP(r), "user:" + username}
	if wait := p.throttle.Check(keys...); wait > 0 {
		lockedOut(w, wait)
		return false
	}
	if _, ok := p.users.Authenticate(username, password); !ok {
		p.throttle.Fail(keys...)
		writeError(w, http.StatusUnauthorized, "Senha atual incorreta.")
		return false
	}
	return true
}

func (p *Panel) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !decode(w, r, &body) || !p.confirmPassword(w, r, me.Username, body.Current) {
		return
	}
	if err := p.users.SetPassword(me.Username, body.New); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	n := p.sessions.RevokeUser(me.Username, me.ID)
	p.log.Info("painel: senha trocada", "user", me.Username, "ip", clientIP(r), "sessoes_encerradas", n)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": n})
}

func (p *Panel) handleTOTPStart(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	if u, _ := p.users.Get(me.Username); u.HasTOTP() {
		writeError(w, http.StatusConflict, "O 2FA já está ligado.")
		return
	}
	secret := auth.NewTOTPSecret()
	uri := auth.TOTPURI("portalframe", me.Username, secret)
	svg, err := auth.QRCodeSVG(uri)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Não consegui gerar o QR code.")
		return
	}
	p.mu.Lock()
	p.pendingTOTP[me.Username] = secret
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{
		"secret": secret,
		"uri":    uri,
		"qr":     "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)),
	})
}

func (p *Panel) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	var body struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &body) {
		return
	}
	p.mu.Lock()
	secret := p.pendingTOTP[me.Username]
	p.mu.Unlock()
	if secret == "" {
		writeError(w, http.StatusBadRequest, "Comece a ativação do 2FA de novo.")
		return
	}
	if !p.totp.Verify(me.Username, secret, body.Code) {
		writeError(w, http.StatusBadRequest, "Código incorreto. Confira se o relógio do celular está certo.")
		return
	}
	if err := p.users.SetTOTP(me.Username, secret); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	p.mu.Lock()
	delete(p.pendingTOTP, me.Username)
	p.mu.Unlock()
	n := p.sessions.RevokeUser(me.Username, me.ID)
	p.log.Info("painel: 2FA ligado", "user", me.Username, "ip", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": n})
}

func (p *Panel) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	var body struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decode(w, r, &body) || !p.confirmPassword(w, r, me.Username, body.Password) {
		return
	}
	u, _ := p.users.Get(me.Username)
	if !u.HasTOTP() {
		writeError(w, http.StatusConflict, "O 2FA já está desligado.")
		return
	}
	if !p.totp.Verify(u.Username, u.TOTPSecret, body.Code) {
		p.throttle.Fail("ip:"+clientIP(r), "user:"+me.Username)
		writeError(w, http.StatusUnauthorized, "Código incorreto ou já usado.")
		return
	}
	if err := p.users.SetTOTP(me.Username, ""); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	p.log.Info("painel: 2FA desligado", "user", me.Username, "ip", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *Panel) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	if !p.sessions.RevokeID(me.Username, r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "Essa sessão já terminou.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *Panel) handleRevokeOthers(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	n := p.sessions.RevokeUser(me.Username, me.ID)
	p.log.Info("painel: outras sessões encerradas", "user", me.Username, "quantas", n)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": n})
}

// ---- usuários ----

func (p *Panel) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	err := p.users.Create(body.Username, body.Password)
	switch {
	case errors.Is(err, auth.ErrUserExists):
		writeError(w, http.StatusConflict, "Já existe um usuário com esse nome.")
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	p.log.Info("painel: usuário criado", "user", auth.NormalizeUsername(body.Username), "por", me.Username, "ip", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *Panel) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	me := sessionFrom(r)
	name := auth.NormalizeUsername(r.PathValue("name"))
	if name == me.Username {
		writeError(w, http.StatusBadRequest, "Você não pode remover a si mesmo.")
		return
	}
	err := p.users.Delete(name)
	switch {
	case errors.Is(err, auth.ErrUserNotFound):
		writeError(w, http.StatusNotFound, "Usuário não encontrado.")
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	p.sessions.RevokeUser(name, "")
	p.log.Info("painel: usuário removido", "user", name, "por", me.Username, "ip", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
