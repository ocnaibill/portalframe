// Package bans guarda quem não pode entrar no proxy: por nick ou por IP
// (endereço único ou faixa CIDR), com motivo e validade opcional.
//
// Fica em bans.json, ao lado do users.json, e vale na hora: não passa pelo
// rascunho/Aplicar da configuração.
package bans

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	KindNick = "nick"
	KindIP   = "ip"
)

// Ban é uma regra de bloqueio.
type Ban struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`  // "nick" ou "ip"
	Value     string     `json:"value"` // nick (como digitado) ou IP/CIDR normalizado
	Reason    string     `json:"reason,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	CreatedBy string     `json:"created_by,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"` // nil = permanente

	prefix netip.Prefix // para KindIP
}

func (b *Ban) expired(now time.Time) bool { return b.ExpiresAt != nil && !now.Before(*b.ExpiresAt) }

// List é o conjunto de bans, seguro para uso concorrente.
type List struct {
	mu   sync.RWMutex
	path string
	bans []*Ban
	now  func() time.Time
}

var (
	validNick = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)

	ErrInvalid = errors.New("ban inválido")
	ErrExists  = errors.New("já existe um ban igual")
)

// Open carrega bans.json (ou começa vazio se o arquivo não existe).
func Open(path string) (*List, error) {
	l := &List{path: path, now: time.Now}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	var saved []*Ban
	if err := json.Unmarshal(b, &saved); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, ban := range saved {
		if err := ban.prepare(); err == nil {
			l.bans = append(l.bans, ban)
		}
	}
	return l, nil
}

// NewMemory cria uma lista sem arquivo (testes).
func NewMemory() *List { return &List{now: time.Now} }

// prepare valida e normaliza o valor.
func (b *Ban) prepare() error {
	b.Value = strings.TrimSpace(b.Value)
	switch b.Kind {
	case KindNick:
		if !validNick.MatchString(b.Value) {
			return fmt.Errorf("%w: nick deve ter de 1 a 16 letras, números ou _", ErrInvalid)
		}
	case KindIP:
		p, err := parsePrefix(b.Value)
		if err != nil {
			return fmt.Errorf("%w: IP ou faixa inválida (ex.: 203.0.113.7 ou 203.0.113.0/24)", ErrInvalid)
		}
		b.prefix = p
		if p.IsSingleIP() {
			b.Value = p.Addr().String()
		} else {
			b.Value = p.String()
		}
	default:
		return fmt.Errorf("%w: tipo deve ser nick ou ip", ErrInvalid)
	}
	return nil
}

func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		if p.Addr().Is4In6() {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// Add cria um ban. duration 0 = permanente.
func (l *List) Add(kind, value, reason, by string, duration time.Duration) (Ban, error) {
	b := &Ban{Kind: kind, Value: value, Reason: strings.TrimSpace(reason), CreatedBy: by}
	if err := b.prepare(); err != nil {
		return Ban{}, err
	}
	if len([]rune(b.Reason)) > 200 {
		return Ban{}, fmt.Errorf("%w: motivo muito longo (máx. 200 caracteres)", ErrInvalid)
	}
	if duration < 0 {
		return Ban{}, fmt.Errorf("%w: duração negativa", ErrInvalid)
	}
	now := l.now()
	b.CreatedAt = now.UTC().Truncate(time.Second)
	if duration > 0 {
		t := now.Add(duration).UTC().Truncate(time.Second)
		b.ExpiresAt = &t
	}
	id := make([]byte, 6)
	rand.Read(id)
	b.ID = hex.EncodeToString(id)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.dropExpired(now)
	for _, o := range l.bans {
		if o.Kind == b.Kind && strings.EqualFold(o.Value, b.Value) {
			return Ban{}, ErrExists
		}
	}
	l.bans = append(l.bans, b)
	if err := l.save(); err != nil {
		l.bans = l.bans[:len(l.bans)-1]
		return Ban{}, err
	}
	return *b, nil
}

// Remove apaga o ban id. Devolve false se ele não existe.
func (l *List) Remove(id string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.bans, func(b *Ban) bool { return b.ID == id })
	if i < 0 {
		return false, nil
	}
	old := l.bans
	l.bans = slices.Delete(slices.Clone(l.bans), i, i+1)
	if err := l.save(); err != nil {
		l.bans = old
		return false, err
	}
	return true, nil
}

// List devolve os bans válidos, dos mais novos para os mais antigos.
func (l *List) List() []Ban {
	now := l.now()
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]Ban, 0, len(l.bans))
	for i := len(l.bans) - 1; i >= 0; i-- {
		if !l.bans[i].expired(now) {
			out = append(out, *l.bans[i])
		}
	}
	return out
}

// Match procura um ban válido para o IP ou o nick (nick vazio: só IP).
// Bans de IP têm prioridade.
func (l *List) Match(ip, nick string) *Ban {
	if l == nil {
		return nil
	}
	addr, err := netip.ParseAddr(ip)
	if err == nil {
		addr = addr.Unmap()
	}
	now := l.now()
	l.mu.RLock()
	defer l.mu.RUnlock()
	var byNick *Ban
	for _, b := range l.bans {
		if b.expired(now) {
			continue
		}
		switch b.Kind {
		case KindIP:
			if err == nil && b.prefix.Contains(addr) {
				c := *b
				return &c
			}
		case KindNick:
			if nick != "" && byNick == nil && strings.EqualFold(b.Value, nick) {
				c := *b
				byNick = &c
			}
		}
	}
	return byNick
}

// Matches diz se o ban vale para esse IP/nick (para derrubar quem já está jogando).
func (b *Ban) Matches(ip, nick string) bool {
	switch b.Kind {
	case KindNick:
		return strings.EqualFold(b.Value, nick)
	case KindIP:
		p := b.prefix
		if !p.IsValid() {
			var err error
			if p, err = parsePrefix(b.Value); err != nil {
				return false
			}
		}
		a, err := netip.ParseAddr(ip)
		return err == nil && p.Contains(a.Unmap())
	}
	return false
}

// dropExpired remove os vencidos da memória (o arquivo é regravado no próximo save).
func (l *List) dropExpired(now time.Time) {
	l.bans = slices.DeleteFunc(slices.Clone(l.bans), func(b *Ban) bool { return b.expired(now) })
}

func (l *List) save() error {
	if l.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(l.bans, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), ".bans-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), l.path)
}

// Message é o que o jogador banido vê ao tentar entrar.
func Message(b *Ban) string {
	var sb strings.Builder
	sb.WriteString("§cVocê está banido deste servidor.")
	if b.Reason != "" {
		sb.WriteString("\n\n§7Motivo: §f" + b.Reason)
	}
	if b.ExpiresAt != nil {
		loc := time.Local
		sb.WriteString("\n§7Até: §f" + b.ExpiresAt.In(loc).Format("02/01/2006 15:04"))
	}
	return sb.String()
}
