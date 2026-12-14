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
	"strings"
	"syscall"

	"github.com/ocnaibill/portalframe/internal/config"
	"github.com/ocnaibill/portalframe/internal/panel"
	"github.com/ocnaibill/portalframe/internal/proxy"
)

var version = "dev"

func main() {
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
	adminPassword := envOr("PORTALFRAME_ADMIN_PASSWORD", cfg.Admin.Password)
	if cfg.Admin.Listen != "" && adminPassword == "" {
		fmt.Fprintln(os.Stderr, "o painel (admin.listen) está ligado mas sem senha: defina PORTALFRAME_ADMIN_PASSWORD ou admin.password")
		os.Exit(1)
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

	if cfg.Admin.Listen != "" {
		p := panel.New(store, srv, adminPassword, version, log)
		go func() {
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
	log.Info("portalframe encerrado")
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
