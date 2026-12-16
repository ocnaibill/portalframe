// Comando portalframe: proxy de Minecraft Java que roteia pelo hostname.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ocnaibill/portalframe/internal/auth"
	"github.com/ocnaibill/portalframe/internal/bans"
	"github.com/ocnaibill/portalframe/internal/config"
	"github.com/ocnaibill/portalframe/internal/history"
	"github.com/ocnaibill/portalframe/internal/panel"
	"github.com/ocnaibill/portalframe/internal/proxy"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "users" {
		os.Exit(usersCommand(os.Args[2:]))
	}
	configPath := flag.String("config", envOr("PORTALFRAME_CONFIG", "config.yaml"), "arquivo de configuração")
	check := flag.Bool("check", false, "só valida a configuração e sai")
	showVersion := flag.Bool("version", false, "mostra a versão e sai")
	flag.Parse()

	if *showVersion {
		fmt.Println("portalframe", version)
		return
	}

	store, err := config.Open(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "erro na configuração %s:\n%v\n", *configPath, err)
		os.Exit(1)
	}
	cfg, _ := store.Current()
	var users *auth.Users
	if cfg.Admin.Listen != "" {
		users, err = auth.OpenUsers(usersPath(*configPath, cfg))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if *check {
		fmt.Printf("configuração ok: %d servidor(es)\n", len(cfg.Routes))
		return
	}

	level := new(slog.LevelVar)
	setLevel(level, cfg.LogLevel)
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Error("não consegui abrir a porta", "listen", cfg.Listen, "err", err)
		os.Exit(1)
	}

	srv := proxy.New(cfg, log)

	// Bans e histórico ficam na pasta do users.json e valem mesmo sem o painel.
	dataDir := filepath.Dir(usersPath(*configPath, cfg))
	banList, err := bans.Open(filepath.Join(dataDir, "bans.json"))
	if err != nil {
		log.Error("não consegui ler os bans", "err", err)
		os.Exit(1)
	}
	hist, err := history.Open(filepath.Join(dataDir, "history.jsonl"))
	if err != nil {
		log.Error("não consegui abrir o histórico", "err", err)
		os.Exit(1)
	}
	defer hist.Close()
	srv.SetBans(banList)
	srv.SetHistory(hist)
	store.OnChange(func(c *config.Config) {
		setLevel(level, c.LogLevel)
		srv.Apply(c)
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// SIGHUP relê o arquivo sem derrubar ninguém.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			newCfg, err := store.Reload()
			if err != nil {
				log.Error("configuração nova inválida, mantendo a atual", "err", err)
				continue
			}
			if newCfg.Listen != cfg.Listen {
				log.Warn("mudar 'listen' só vale depois de reiniciar", "atual", cfg.Listen, "novo", newCfg.Listen)
			}
			log.Info("configuração recarregada", "servidores", len(newCfg.Routes))
		}
	}()

	if cfg.Admin.Password != "" || os.Getenv("PORTALFRAME_ADMIN_PASSWORD") != "" {
		log.Warn("admin.password e PORTALFRAME_ADMIN_PASSWORD não são mais usados: o painel agora tem usuários. Remova a senha antiga do arquivo/ambiente.")
	}
	panelDone := make(chan struct{})
	if cfg.Admin.Listen == "" {
		close(panelDone)
	} else {
		p := panel.New(store, srv, users, version, log)
		p.SetMetricsFile(filepath.Join(dataDir, "metrics.json"))
		p.SetModeration(banList, hist)
		if tok := p.SetupToken(); tok != "" {
			log.Warn("nenhum usuário no painel ainda: abra o painel e crie o primeiro com este código de configuração",
				"codigo", tok, "painel", cfg.Admin.Listen)
		}
		go func() {
			defer close(panelDone)
			if err := p.Serve(ctx, cfg.Admin.Listen); err != nil {
				log.Error("painel parou com erro", "listen", cfg.Admin.Listen, "err", err)
			}
		}()
		log.Info("painel web ligado", "listen", cfg.Admin.Listen)
	}

	log.Info("portalframe iniciado", "version", version, "listen", ln.Addr().String(), "servidores", len(cfg.Routes))
	for _, r := range cfg.Routes {
		log.Info("servidor", "name", r.Name, "hosts", strings.Join(r.Hosts, ","), "backend", r.Backend)
	}
	if err := srv.Serve(ctx, ln); err != nil {
		log.Error("proxy parou com erro", "err", err)
		os.Exit(1)
	}
	// Espera o painel salvar as métricas.
	select {
	case <-panelDone:
	case <-time.After(5 * time.Second):
	}
	log.Info("portalframe encerrado")
}

// usersPath resolve o arquivo de usuários (relativo à pasta da configuração).
func usersPath(configPath string, cfg *config.Config) string {
	f := cfg.Admin.UsersFile
	if f == "" {
		f = "users.json"
	}
	if filepath.IsAbs(f) {
		return f
	}
	return filepath.Join(filepath.Dir(configPath), f)
}

func setLevel(v *slog.LevelVar, s string) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		l = slog.LevelInfo
	}
	v.Set(l)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
