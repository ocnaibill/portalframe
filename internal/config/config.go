// Package config carrega e valida a configuração do portalframe.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration aceita valores como "5s" ou "1m30s" no YAML.
type Duration time.Duration

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("duração inválida %q: %w", s, err)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalYAML() (any, error) { return time.Duration(d).String(), nil }

// Std devolve o valor como time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

type Config struct {
	Listen      string      `yaml:"listen"`
	LogLevel    string      `yaml:"log_level"`
	Timeouts    Timeouts    `yaml:"timeouts"`
	RateLimit   RateLimit   `yaml:"rate_limit"`
	UnknownHost UnknownHost `yaml:"unknown_host"`
	Routes      []Route     `yaml:"routes"`
}

type Timeouts struct {
	// Handshake é o tempo máximo para o cliente mandar Handshake e Login Start.
	Handshake Duration `yaml:"handshake"`
	// Dial é o tempo máximo para conectar no servidor de destino.
	Dial Duration `yaml:"dial"`
}

type RateLimit struct {
	// PerMinute é quantas conexões novas cada IP pode abrir por minuto (0 desliga).
	PerMinute int `yaml:"per_minute"`
	// Burst é quantas conexões o IP pode abrir de uma vez antes do limite valer.
	Burst int `yaml:"burst"`
	// MaxConcurrent é quantas conexões simultâneas cada IP pode ter (0 desliga).
	MaxConcurrent int `yaml:"max_concurrent_per_ip"`
}

type UnknownHost struct {
	// MOTD mostrado na lista de servidores para um endereço sem rota.
	MOTD string `yaml:"motd"`
	// KickMessage mostrado ao tentar entrar por um endereço sem rota.
	KickMessage string `yaml:"kick_message"`
}

type Route struct {
	Name    string   `yaml:"name"`
	Hosts   []string `yaml:"hosts"`
	Backend string   `yaml:"backend"`
	// OfflineMOTD aparece na lista quando o servidor de destino não responde.
	OfflineMOTD string `yaml:"offline_motd"`
	// OfflineKick aparece ao tentar entrar com o servidor de destino fora do ar.
	OfflineKick string `yaml:"offline_kick"`
	// ProxyProtocol envia o cabeçalho PROXY protocol v2 com o IP real do jogador.
	// Só ligue se o servidor de destino estiver configurado para aceitar.
	ProxyProtocol bool `yaml:"proxy_protocol"`
}

// Default devolve uma configuração com valores padrão e sem rotas.
func Default() *Config {
	return &Config{
		Listen:   ":25565",
		LogLevel: "info",
		Timeouts: Timeouts{
			Handshake: Duration(5 * time.Second),
			Dial:      Duration(3 * time.Second),
		},
		RateLimit: RateLimit{PerMinute: 30, Burst: 10, MaxConcurrent: 5},
		UnknownHost: UnknownHost{
			MOTD:        "§cServidor não encontrado",
			KickMessage: "Esse endereço não aponta para nenhum servidor.",
		},
	}
}

// Load lê o arquivo YAML em path, aplica os padrões e valida.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse interpreta o YAML, aplica os padrões e valida.
// Campos desconhecidos são erro, para pegar erros de digitação.
func Parse(b []byte) (*Config, error) {
	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	// io.EOF = arquivo vazio, que vale como "só os padrões".
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: %w", err)
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) normalize() {
	for i := range c.Routes {
		r := &c.Routes[i]
		for j, h := range r.Hosts {
			r.Hosts[j] = NormalizeHost(h)
		}
		if r.Name == "" && len(r.Hosts) > 0 {
			r.Name = r.Hosts[0]
		}
		if r.OfflineMOTD == "" {
			r.OfflineMOTD = "§7" + r.Name + " §cestá offline"
		}
		if r.OfflineKick == "" {
			r.OfflineKick = "O servidor " + r.Name + " está offline no momento."
		}
	}
}

// NormalizeHost deixa o hostname no mesmo formato que o proxy usa para buscar.
func NormalizeHost(h string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
}

// Validate confere se a configuração faz sentido.
func (c *Config) Validate() error {
	var errs []error
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		errs = append(errs, fmt.Errorf("listen %q: %w", c.Listen, err))
	}
	if c.Timeouts.Handshake <= 0 || c.Timeouts.Dial <= 0 {
		errs = append(errs, errors.New("timeouts precisam ser maiores que zero"))
	}
	if c.RateLimit.PerMinute < 0 || c.RateLimit.Burst < 0 || c.RateLimit.MaxConcurrent < 0 {
		errs = append(errs, errors.New("rate_limit não aceita valores negativos"))
	}
	if c.RateLimit.PerMinute > 0 && c.RateLimit.Burst < 1 {
		errs = append(errs, errors.New("rate_limit.burst precisa ser pelo menos 1 quando per_minute está ligado"))
	}
	seen := map[string]string{}
	for i, r := range c.Routes {
		label := fmt.Sprintf("routes[%d] (%s)", i, r.Name)
		if len(r.Hosts) == 0 {
			errs = append(errs, fmt.Errorf("%s: precisa de pelo menos um host", label))
		}
		for _, h := range r.Hosts {
			if h == "" {
				errs = append(errs, fmt.Errorf("%s: host vazio", label))
				continue
			}
			if other, ok := seen[h]; ok {
				errs = append(errs, fmt.Errorf("%s: host %q já usado em %s", label, h, other))
			}
			seen[h] = r.Name
		}
		if _, port, err := net.SplitHostPort(r.Backend); err != nil || port == "" {
			errs = append(errs, fmt.Errorf("%s: backend %q precisa estar no formato ip:porta", label, r.Backend))
		}
	}
	return errors.Join(errs...)
}
