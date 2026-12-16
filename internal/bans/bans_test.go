package bans

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMatchNickAndIP(t *testing.T) {
	l := NewMemory()
	if _, err := l.Add(KindNick, "Griefer_01", "quebrou a vila", "ana", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(KindIP, "203.0.113.0/24", "", "ana", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(KindIP, "::ffff:198.51.100.7", "", "ana", 0); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		ip, nick string
		want     string
	}{
		{"192.0.2.1", "griefer_01", "Griefer_01"}, // nick sem diferenciar maiúsculas
		{"203.0.113.99", "Steve", "203.0.113.0/24"},
		{"203.0.113.99", "", "203.0.113.0/24"},   // só IP (lista de servidores)
		{"198.51.100.7", "Alex", "198.51.100.7"}, // IPv4 dentro de IPv6 é normalizado
		{"192.0.2.1", "Steve", ""},
		{"192.0.2.1", "", ""},
	}
	for _, c := range cases {
		b := l.Match(c.ip, c.nick)
		got := ""
		if b != nil {
			got = b.Value
		}
		if got != c.want {
			t.Errorf("Match(%q, %q) = %q, quero %q", c.ip, c.nick, got, c.want)
		}
	}
}

func TestValidationAndDuplicates(t *testing.T) {
	l := NewMemory()
	for _, bad := range [][2]string{{KindNick, "nome com espaço"}, {KindNick, "abcdefghijklmnopq"}, {KindIP, "999.1.1.1"}, {KindIP, "x/24"}, {"outro", "a"}} {
		if _, err := l.Add(bad[0], bad[1], "", "", 0); !errors.Is(err, ErrInvalid) {
			t.Errorf("Add(%q, %q) err = %v", bad[0], bad[1], err)
		}
	}
	if _, err := l.Add(KindNick, "Steve", "", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(KindNick, "STEVE", "", "", 0); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicado: %v", err)
	}
}

func TestExpiryAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bans.json")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	l.now = func() time.Time { return now }
	tmp, _ := l.Add(KindNick, "Temporario", "spam", "ana", time.Hour)
	if _, err := l.Add(KindNick, "Permanente", "", "ana", 0); err != nil {
		t.Fatal(err)
	}
	if l.Match("", "Temporario") == nil {
		t.Fatal("ban temporário deveria valer agora")
	}
	if !strings.Contains(Message(&tmp), "spam") || !strings.Contains(Message(&tmp), "Até") {
		t.Fatalf("mensagem: %q", Message(&tmp))
	}

	later := now.Add(2 * time.Hour)
	l.now = func() time.Time { return later }
	if l.Match("", "Temporario") != nil || len(l.List()) != 1 {
		t.Fatal("ban vencido ainda vale")
	}

	// Recarrega do arquivo e remove.
	l2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if l2.Match("1.2.3.4", "permanente") == nil {
		t.Fatal("ban não voltou do arquivo")
	}
	id := l2.List()[0].ID
	if ok, err := l2.Remove(id); !ok || err != nil {
		t.Fatalf("Remove: %v %v", ok, err)
	}
	l3, _ := Open(path)
	if l3.Match("", "Permanente") != nil {
		t.Fatal("remoção não foi salva")
	}
}
