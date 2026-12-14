package config

import (
	"strings"
	"testing"
	"time"
)

func TestParseExample(t *testing.T) {
	cfg, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Routes) == 0 {
		t.Fatal("exemplo deveria ter rotas")
	}
}

func TestParseDefaultsAndNormalize(t *testing.T) {
	cfg, err := Parse([]byte(`
timeouts:
  dial: 1500ms
routes:
  - hosts: ["Server1.Example.Com."]
    backend: 192.168.0.10:25567
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":25565" || cfg.Timeouts.Handshake.Std() != 5*time.Second {
		t.Fatalf("padrões não aplicados: %+v", cfg)
	}
	if cfg.Timeouts.Dial.Std() != 1500*time.Millisecond {
		t.Fatalf("dial = %v", cfg.Timeouts.Dial.Std())
	}
	r := cfg.Routes[0]
	if r.Hosts[0] != "server1.example.com" || r.Name != "server1.example.com" || r.OfflineMOTD == "" {
		t.Fatalf("rota não normalizada: %+v", r)
	}
}

func TestParseEmptyFile(t *testing.T) {
	if _, err := Parse(nil); err != nil {
		t.Fatal(err)
	}
}

func TestValidateErrors(t *testing.T) {
	cases := map[string]string{
		"campo desconhecido": "listn: :25565",
		"backend sem porta": `
routes:
  - hosts: [a.dev]
    backend: 192.168.0.10`,
		"host duplicado": `
routes:
  - hosts: [a.dev]
    backend: 10.0.0.1:25565
  - hosts: [A.dev]
    backend: 10.0.0.2:25565`,
		"sem hosts": `
routes:
  - backend: 10.0.0.1:25565`,
	}
	for name, y := range cases {
		if _, err := Parse([]byte(strings.TrimSpace(y))); err == nil {
			t.Errorf("%s: esperava erro", name)
		}
	}
}
