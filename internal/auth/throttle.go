package auth

import (
	"sync"
	"time"
)

const (
	freeAttempts  = 5                // erros permitidos antes de começar a bloquear
	failureWindow = 15 * time.Minute // erros mais antigos que isso são esquecidos
	firstLockout  = 30 * time.Second // primeiro bloqueio; dobra a cada erro a mais
	maxLockout    = 15 * time.Minute
)

// Throttle bloqueia tentativas de login depois de vários erros seguidos,
// com tempo de espera que dobra a cada erro. Vale por IP e por usuário,
// separadamente, para segurar tanto um IP tentando vários usuários quanto
// vários IPs tentando o mesmo usuário.
type Throttle struct {
	mu  sync.Mutex
	m   map[string]*throttleState
	now func() time.Time
}

type throttleState struct {
	fails int
	last  time.Time
	until time.Time
}

func NewThrottle() *Throttle { return &Throttle{m: map[string]*throttleState{}, now: time.Now} }

// Check devolve quanto tempo falta para as chaves poderem tentar de novo (0 = pode).
func (t *Throttle) Check(keys ...string) time.Duration {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	var wait time.Duration
	for _, k := range keys {
		if st, ok := t.m[k]; ok && st.until.After(now) {
			wait = max(wait, st.until.Sub(now))
		}
	}
	return wait
}

// Fail registra um erro para cada chave.
func (t *Throttle) Fail(keys ...string) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, st := range t.m { // limpeza de quem já está quieto há tempo
		if now.Sub(st.last) > failureWindow && !st.until.After(now) {
			delete(t.m, k)
		}
	}
	for _, k := range keys {
		st := t.m[k]
		if st == nil || now.Sub(st.last) > failureWindow {
			st = &throttleState{}
			t.m[k] = st
		}
		st.fails++
		st.last = now
		if over := st.fails - freeAttempts; over >= 0 {
			d := firstLockout << min(over, 10)
			st.until = now.Add(min(d, maxLockout))
		}
	}
}

// Success zera os erros das chaves.
func (t *Throttle) Success(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range keys {
		delete(t.m, k)
	}
}
