package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(path, []byte(`
admin:
  listen: ":8080"
  password: segredo
routes:
  - name: s1
    hosts: [a.dev]
    backend: 10.0.0.1:25565
`), 0o640)

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var notified *Config
	st.OnChange(func(c *Config) { notified = c })

	cfg, rev := st.Current()
	cfg.Admin = Admin{} // o painel nunca manda admin; precisa ser preservado
	cfg.Routes = append(cfg.Routes, Route{Name: "s2", Hosts: []string{" B.dev. "}, Backend: "10.0.0.2:25565"})
	newRev, err := st.Update(rev, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if newRev == rev || notified == nil || len(notified.Routes) != 2 {
		t.Fatalf("mudança não aplicada: rev %d→%d notified=%v", rev, newRev, notified)
	}

	// O arquivo gravado precisa carregar de novo igual, com admin preservado.
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.Admin.Password != "segredo" || again.Routes[1].Hosts[0] != "b.dev" {
		t.Fatalf("arquivo gravado errado: %+v", again)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Fatalf("permissão do arquivo mudou: %v", fi.Mode().Perm())
	}

	// Revisão velha = conflito.
	if _, err := st.Update(rev, cfg); !errors.Is(err, ErrConflict) {
		t.Fatalf("esperava conflito, veio %v", err)
	}

	// Config inválida não grava nada.
	bad, rev2 := st.Current()
	bad.Routes[0].Backend = "sem-porta"
	if _, err := st.Update(rev2, bad); err == nil || !strings.Contains(err.Error(), "ip:porta") {
		t.Fatalf("esperava erro de validação, veio %v", err)
	}
	if cur, _ := st.Current(); cur.Routes[0].Backend != "10.0.0.1:25565" {
		t.Fatal("config inválida foi aplicada")
	}
}
