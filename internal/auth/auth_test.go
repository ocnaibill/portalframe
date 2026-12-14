package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTOTPRFC6238(t *testing.T) {
	// Vetor da RFC 6238 (SHA-1, segredo "12345678901234567890"), 6 últimos dígitos.
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	cases := map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"}
	for ts, want := range cases {
		got, err := TOTPCode(secret, time.Unix(ts, 0))
		if err != nil || got != want {
			t.Fatalf("t=%d: %s, queria %s (%v)", ts, got, want, err)
		}
	}
}

func TestTOTPGuard(t *testing.T) {
	secret := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	g := NewTOTPGuard()
	g.now = func() time.Time { return now }

	code, _ := TOTPCode(secret, now)
	if !g.Verify("ana", secret, code) {
		t.Fatal("código certo recusado")
	}
	if g.Verify("ana", secret, code) {
		t.Fatal("o mesmo código não pode ser usado duas vezes")
	}
	prev, _ := TOTPCode(secret, now.Add(-30*time.Second))
	if g.Verify("ana", secret, prev) {
		t.Fatal("código de janela anterior à já usada não pode valer")
	}
	next, _ := TOTPCode(secret, now.Add(30*time.Second))
	if !g.Verify("ana", secret, next) {
		t.Fatal("código da próxima janela (relógio adiantado) deveria valer")
	}
	old, _ := TOTPCode(secret, now.Add(-5*time.Minute))
	if g.Verify("bia", secret, old) {
		t.Fatal("código de 5 minutos atrás não pode valer")
	}
	if g.Verify("bia", secret, "abc") {
		t.Fatal("código malformado não pode valer")
	}
}

func TestQRCodeSVG(t *testing.T) {
	svg, err := QRCodeSVG(TOTPURI("portalframe", "ana", NewTOTPSecret()))
	if err != nil || !strings.HasPrefix(svg, "<svg") || !strings.Contains(svg, "M") {
		t.Fatalf("svg inválido: %v", err)
	}
}

func TestUsers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	u, err := OpenUsers(path)
	if err != nil || u.Count() != 0 {
		t.Fatalf("arquivo novo deveria estar vazio: %v", err)
	}
	if err := u.Create("Ana", "curta"); err == nil {
		t.Fatal("senha curta deveria ser recusada")
	}
	if err := u.Create("ana", "ana-senha-longa"); err == nil {
		t.Fatal("senha com o nome do usuário deveria ser recusada")
	}
	if err := u.Create("x", "uma senha bem longa"); err == nil {
		t.Fatal("nome de usuário curto deveria ser recusado")
	}
	if err := u.Create(" Ana ", "uma senha bem longa"); err != nil {
		t.Fatal(err)
	}
	if err := u.Create("ana", "outra senha longa"); err != ErrUserExists {
		t.Fatalf("esperava ErrUserExists, veio %v", err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("arquivo de usuários precisa ser 0600, está %v", fi.Mode().Perm())
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "uma senha bem longa") {
		t.Fatal("senha em texto puro no arquivo")
	}

	if _, ok := u.Authenticate("ANA", "uma senha bem longa"); !ok {
		t.Fatal("login certo recusado")
	}
	if _, ok := u.Authenticate("ana", "senha errada!!"); ok {
		t.Fatal("senha errada aceita")
	}
	if _, ok := u.Authenticate("ninguem", "uma senha bem longa"); ok {
		t.Fatal("usuário inexistente aceito")
	}
	if err := u.Delete("ana"); err != ErrLastUser {
		t.Fatalf("esperava ErrLastUser, veio %v", err)
	}

	// Mudança feita por outro processo (comando `portalframe users`) é percebida.
	other, _ := OpenUsers(path)
	if err := other.SetPassword("ana", "senha trocada por fora"); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	os.Chtimes(path, future, future)
	if _, ok := u.Authenticate("ana", "senha trocada por fora"); !ok {
		t.Fatal("não releu o arquivo alterado por fora")
	}
}

func TestSessions(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewSessions()
	s.now = func() time.Time { return now }

	tok, sess := s.Create("ana", "10.0.0.1", "Firefox")
	tok2, _ := s.Create("ana", "10.0.0.2", "Chrome")
	if _, ok := s.Validate(tok); !ok {
		t.Fatal("sessão nova inválida")
	}
	if _, ok := s.Validate("token-inventado"); ok {
		t.Fatal("token inventado aceito")
	}
	if n := s.RevokeUser("ana", sess.ID); n != 1 {
		t.Fatalf("deveria derrubar 1 outra sessão, derrubou %d", n)
	}
	if _, ok := s.Validate(tok2); ok {
		t.Fatal("sessão derrubada continua valendo")
	}
	now = now.Add(SessionIdle + time.Minute)
	if _, ok := s.Validate(tok); ok {
		t.Fatal("sessão parada há mais que SessionIdle continua valendo")
	}
}

func TestThrottle(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	th := NewThrottle()
	th.now = func() time.Time { return now }

	for i := 0; i < freeAttempts-1; i++ {
		th.Fail("ip:1")
	}
	if th.Check("ip:1") != 0 {
		t.Fatal("bloqueou antes do limite")
	}
	th.Fail("ip:1")
	if w := th.Check("ip:1"); w != firstLockout {
		t.Fatalf("primeiro bloqueio deveria ser %v, foi %v", firstLockout, w)
	}
	th.Fail("ip:1")
	if w := th.Check("ip:1", "user:ana"); w != 2*firstLockout {
		t.Fatalf("segundo bloqueio deveria dobrar, foi %v", w)
	}
	now = now.Add(2 * firstLockout)
	if th.Check("ip:1") != 0 {
		t.Fatal("bloqueio não expirou")
	}
	th.Success("ip:1")
	th.Fail("ip:1")
	if th.Check("ip:1") != 0 {
		t.Fatal("depois de um acerto, a contagem deveria recomeçar")
	}
}
