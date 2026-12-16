package panel

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/ocnaibill/portalframe/internal/bans"
	"github.com/ocnaibill/portalframe/internal/history"
)

// SetModeration liga a lista de bans e o histórico (os mesmos que o proxy usa).
func (p *Panel) SetModeration(b *bans.List, h *history.Store) {
	p.bans, p.history = b, h
}

// GET /api/bans
func (p *Panel) handleListBans(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"bans": p.bans.List()})
}

// POST /api/bans {kind, value, reason, minutes}: cria o ban e derruba quem
// estiver jogando e bater com ele.
func (p *Panel) handleCreateBan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind    string `json:"kind"`
		Value   string `json:"value"`
		Reason  string `json:"reason"`
		Minutes int64  `json:"minutes"` // 0 = permanente
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Minutes < 0 || body.Minutes > 10*365*24*60 {
		writeError(w, http.StatusBadRequest, "Duração inválida.")
		return
	}
	by := sessionFrom(r).Username
	ban, err := p.bans.Add(body.Kind, body.Value, body.Reason, by, time.Duration(body.Minutes)*time.Minute)
	switch {
	case errors.Is(err, bans.ErrExists):
		writeError(w, http.StatusConflict, "Já existe um ban para esse "+kindLabel(body.Kind)+".")
		return
	case errors.Is(err, bans.ErrInvalid):
		writeError(w, http.StatusBadRequest, banErrorText(err))
		return
	case err != nil:
		p.log.Error("painel: não consegui salvar o ban", "err", err)
		writeError(w, http.StatusInternalServerError, "Não consegui salvar o ban.")
		return
	}

	kicked := 0
	for _, s := range p.proxy.Sessions() {
		if ban.Matches(s.IP, s.Player) && p.proxy.Kick(s.ID, "banido pelo painel") {
			kicked++
		}
	}
	p.log.Info("painel: ban criado", "user", by, "kind", ban.Kind, "value", ban.Value,
		"reason", ban.Reason, "expires", ban.ExpiresAt, "desconectados", kicked)
	writeJSON(w, http.StatusOK, map[string]any{"ban": ban, "kicked": kicked})
}

// DELETE /api/bans/{id}
func (p *Panel) handleDeleteBan(w http.ResponseWriter, r *http.Request) {
	ok, err := p.bans.Remove(r.PathValue("id"))
	if err != nil {
		p.log.Error("painel: não consegui remover o ban", "err", err)
		writeError(w, http.StatusInternalServerError, "Não consegui remover o ban.")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "Esse ban não existe mais.")
		return
	}
	p.log.Info("painel: ban removido", "user", sessionFrom(r).Username, "id", r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// GET /api/history?q=&route=&outcome=&before=&limit=
func (p *Panel) handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, _ := strconv.ParseUint(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	events, next := p.history.Query(history.Filter{
		Query: q.Get("q"), Route: q.Get("route"), Outcome: q.Get("outcome"),
		Before: before, Limit: limit,
	})
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "next": next})
}

// GET /api/history/players?q=
func (p *Panel) handleHistoryPlayers(w http.ResponseWriter, r *http.Request) {
	players := p.history.Players(r.URL.Query().Get("q"))
	if len(players) > 500 {
		players = players[:500]
	}
	writeJSON(w, http.StatusOK, map[string]any{"players": players})
}

func kindLabel(kind string) string {
	if kind == bans.KindIP {
		return "IP"
	}
	return "nick"
}

// banErrorText tira o "ban inválido: " do erro e põe a primeira letra maiúscula.
func banErrorText(err error) string {
	msg := err.Error()
	const prefix = "ban inválido: "
	if len(msg) > len(prefix) && msg[:len(prefix)] == prefix {
		msg = msg[len(prefix):]
	}
	if msg == "" {
		return msg
	}
	r := []rune(msg)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r) + "."
}
