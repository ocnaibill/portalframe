package panel

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

const (
	eventsTick     = 3 * time.Second        // status dos servidores (latência, contagem)
	eventsDebounce = 250 * time.Millisecond // junta entradas/saídas em rajada
)

// handleEvents mantém o painel ao vivo (Server-Sent Events): manda a visão
// geral na hora em que alguém entra ou sai e, fora isso, a cada 3 s.
func (p *Panel) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming não suportado.")
		return
	}
	cookie, _ := r.Cookie(cookieName)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // proxies reversos não seguram os eventos
	ctx := r.Context()

	send := func(event string, v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}

	fmt.Fprint(w, "retry: 2000\n\n")
	if !send("overview", p.overview(ctx)) {
		return
	}
	tick := time.NewTicker(eventsTick)
	defer tick.Stop()
	for {
		changed := p.proxy.Changed()
		select {
		case <-ctx.Done():
			return
		case <-changed:
			select {
			case <-time.After(eventsDebounce):
			case <-ctx.Done():
				return
			}
			p.status.expire()
		case <-tick.C:
			// A sessão do painel pode ter sido encerrada (logout em outra aba,
			// senha trocada): aí o navegador volta para o login.
			if cookie == nil {
				return
			}
			if _, ok := p.sessions.Validate(cookie.Value); !ok {
				send("logout", map[string]bool{"ok": true})
				return
			}
		}
		if !send("overview", p.overview(ctx)) {
			return
		}
	}
}
