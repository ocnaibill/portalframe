package proxy

import (
	"context"
	"sync"
	"time"
)

// Limiter limita conexões por IP: um balde de fichas para a taxa de conexões
// novas e um contador de conexões simultâneas.
type Limiter struct {
	mu            sync.Mutex
	perMinute     float64
	burst         float64
	maxConcurrent int
	ips           map[string]*ipState
	now           func() time.Time
}

type ipState struct {
	tokens float64
	last   time.Time
	active int
}

func NewLimiter(perMinute, burst, maxConcurrent int) *Limiter {
	l := &Limiter{ips: map[string]*ipState{}, now: time.Now}
	l.SetLimits(perMinute, burst, maxConcurrent)
	return l
}

// SetLimits troca os limites sem perder o estado atual (usado ao recarregar a config).
func (l *Limiter) SetLimits(perMinute, burst, maxConcurrent int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.perMinute, l.burst, l.maxConcurrent = float64(perMinute), float64(burst), maxConcurrent
}

// Acquire registra uma conexão nova do ip. Se ok for true, release precisa
// ser chamado quando a conexão terminar.
func (l *Limiter) Acquire(ip string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	st := l.ips[ip]
	if st == nil {
		st = &ipState{tokens: l.burst, last: now}
		l.ips[ip] = st
	}
	st.tokens = min(l.burst, st.tokens+now.Sub(st.last).Minutes()*l.perMinute)
	st.last = now

	if l.maxConcurrent > 0 && st.active >= l.maxConcurrent {
		return nil, false
	}
	if l.perMinute > 0 {
		if st.tokens < 1 {
			return nil, false
		}
		st.tokens--
	}
	st.active++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			st.active--
			l.mu.Unlock()
		})
	}, true
}

// Run limpa periodicamente os IPs que não têm conexões e já recuperaram todas
// as fichas, para o mapa não crescer para sempre.
func (l *Limiter) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.cleanup()
		}
	}
}

func (l *Limiter) cleanup() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for ip, st := range l.ips {
		full := l.perMinute == 0 || st.tokens+now.Sub(st.last).Minutes()*l.perMinute >= l.burst
		if st.active == 0 && full {
			delete(l.ips, ip)
		}
	}
}
