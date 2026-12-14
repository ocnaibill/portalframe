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

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "erro na configuração %s:\n%v\n", *configPath, err)
		os.Exit(1)
	}
	if *check {
		fmt.Printf("configuração ok: %d rota(s)\n", len(cfg.Routes))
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// SIGHUP recarrega a configuração sem derrubar ninguém.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			newCfg, err := config.Load(*configPath)
			if err != nil {
				log.Error("configuração nova inválida, mantendo a atual", "err", err)
				continue
			}
			if newCfg.Listen != cfg.Listen {
				log.Warn("mudar 'listen' só vale depois de reiniciar", "atual", cfg.Listen, "novo", newCfg.Listen)
			}
			setLevel(level, newCfg.LogLevel)
			srv.Apply(newCfg)
			log.Info("configuração recarregada", "rotas", len(newCfg.Routes))
		}
	}()

	log.Info("portalframe iniciado", "version", version, "listen", ln.Addr().String(), "rotas", len(cfg.Routes))
	for _, r := range cfg.Routes {
		log.Info("rota", "name", r.Name, "hosts", strings.Join(r.Hosts, ","), "backend", r.Backend)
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
