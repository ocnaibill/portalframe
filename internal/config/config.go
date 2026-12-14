// Package config carrega, valida e grava a configuração do portalframe.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration aceita valores como "5s" ou "1m30s" no YAML e no JSON.
type Duration time.Duration

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	return d.parse(s)
}

func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	return d.parse(s)
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Duration) parse(s string) error {
	v, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return fmt.Errorf("duração inválida %q (use algo como 5s ou 1m)", s)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) String() string { return time.Duration(d).String() }

// Std devolve o valor como time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

type Config struct {
	Listen      string      `yaml:"listen" json:"listen"`
	LogLevel    string      `yaml:"log_level" json:"log_level"`
	Admin       Admin       `yaml:"admin" json:"-"`
	Timeouts    Timeouts    `yaml:"timeouts" json:"timeouts"`
	RateLimit   RateLimit   `yaml:"rate_limit" json:"rate_limit"`
	UnknownHost UnknownHost `yaml:"unknown_host" json:"unknown_host"`
	Routes      []Route     `yaml:"routes" json:"routes"`
}

// Admin configura o painel web. Ele não é editável pelo próprio painel.
type Admin struct {
	// Listen é o endereço do painel (ex.: "0.0.0.0:8080"). Vazio desliga o painel.
	Listen string `yaml:"listen,omitempty"`
	// UsersFile é o arquivo com as contas do painel. Caminho relativo é
	// relativo à pasta do arquivo de configuração. Padrão: users.json.
	UsersFile string `yaml:"users_file,omitempty"`
	// Password era a senha única das versões antigas. Não é mais usada:
	// fica aqui só para avisar quem ainda tem ela no arquivo.
	Password string `yaml:"password,omitempty"`
}

type Timeouts struct {
	// Handshake é o tempo máximo para o cliente mandar Handshake e Login Start.
	Handshake Duration `yaml:"handshake" json:"handshake"`
	// Dial é o tempo máximo para conectar no servidor de destino.
	Dial Duration `yaml:"dial" json:"dial"`
}

type RateLimit struct {
	// PerMinute é quantas conexões novas cada IP pode abrir por minuto (0 desliga).
	PerMinute int `yaml:"per_minute" json:"per_minute"`
	// Burst é quantas conexões o IP pode abrir de uma vez antes do limite valer.
	Burst int `yaml:"burst" json:"burst"`
	// MaxConcurrent é quantas conexões simultâneas cada IP pode ter (0 desliga).
	MaxConcurrent int `yaml:"max_concurrent_per_ip" json:"max_concurrent_per_ip"`
}

type UnknownHost struct {
	// MOTD mostrado na lista de servidores para um endereço sem rota.
	MOTD string `yaml:"motd" json:"motd"`
	// KickMessage mostrado ao tentar entrar por um endereço sem rota.
	KickMessage string `yaml:"kick_message" json:"kick_message"`
}

type Route struct {
	Name    string   `yaml:"name" json:"name"`
	Hosts   []string `yaml:"hosts" json:"hosts"`
	Backend string   `yaml:"backend" json:"backend"`
	// OfflineMOTD aparece na lista quando o servidor de destino não responde.
	OfflineMOTD string `yaml:"offline_motd" json:"offline_motd"`
	// OfflineKick aparece ao tentar entrar com o servidor de destino fora do ar.
	OfflineKick string `yaml:"offline_kick" json:"offline_kick"`
	// ProxyProtocol envia o cabeçalho PROXY protocol v2 com o IP real do jogador.
	// Só ligue se o servidor de destino estiver configurado para aceitar.
	ProxyProtocol bool `yaml:"proxy_protocol" json:"proxy_protocol"`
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
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Marshal gera o YAML da configuração.
func (c *Config) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# portalframe — gerado pelo painel. Comentários feitos à mão não são preservados.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	enc.Close()
	return buf.Bytes(), nil
}

// Clone devolve uma cópia independente da configuração.
func (c *Config) Clone() *Config {
	out := *c
	out.Routes = make([]Route, len(c.Routes))
	for i, r := range c.Routes {
		r.Hosts = append([]string(nil), r.Hosts...)
		out.Routes[i] = r
	}
	return &out
}

// Normalize limpa os campos (hostnames em minúsculas, espaços) e preenche
// nomes e mensagens que ficaram vazios.
func (c *Config) Normalize() {
	c.Listen = strings.TrimSpace(c.Listen)
	c.LogLevel = strings.ToLower(strings.TrimSpace(c.LogLevel))
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	for i := range c.Routes {
		r := &c.Routes[i]
		r.Name = strings.TrimSpace(r.Name)
		r.Backend = strings.TrimSpace(r.Backend)
		hosts := r.Hosts[:0]
		for _, h := range r.Hosts {
			if h = NormalizeHost(h); h != "" {
				hosts = append(hosts, h)
			}
		}
		r.Hosts = hosts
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
		errs = append(errs, fmt.Errorf("listen %q precisa estar no formato ip:porta ou :porta", c.Listen))
	}
	if c.Admin.Listen != "" {
		if _, _, err := net.SplitHostPort(c.Admin.Listen); err != nil {
			errs = append(errs, fmt.Errorf("admin.listen %q precisa estar no formato ip:porta ou :porta", c.Admin.Listen))
		}
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("log_level %q inválido (use debug, info, warn ou error)", c.LogLevel))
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
	hosts := map[string]string{}
	names := map[string]bool{}
	for i, r := range c.Routes {
		label := fmt.Sprintf("servidor %d (%s)", i+1, r.Name)
		if r.Name != "" {
			if names[r.Name] {
				errs = append(errs, fmt.Errorf("%s: nome repetido", label))
			}
			names[r.Name] = true
		}
		if len(r.Hosts) == 0 {
			errs = append(errs, fmt.Errorf("%s: precisa de pelo menos um endereço", label))
		}
		for _, h := range r.Hosts {
			if other, ok := hosts[h]; ok {
				errs = append(errs, fmt.Errorf("%s: endereço %q já usado em %s", label, h, other))
			}
			hosts[h] = r.Name
		}
		if _, port, err := net.SplitHostPort(r.Backend); err != nil || port == "" {
			errs = append(errs, fmt.Errorf("%s: destino %q precisa estar no formato ip:porta", label, r.Backend))
		}
	}
	return errors.Join(errs...)
}
