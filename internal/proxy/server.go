// Package proxy é o núcleo do portalframe: aceita conexões na porta pública,
// lê o Handshake, descobre o servidor pelo hostname e repassa os bytes.
package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ocnaibill/portalframe/internal/config"
	"github.com/ocnaibill/portalframe/internal/protocol"
)

const (
	maxHandshakeLen  = 1024     // handshake: endereço até 255 chars + alguns campos
	maxLoginStartLen = 8 * 1024 // login start da 1.19.0–1.19.2 pode trazer chave pública + assinatura
	versionName      = "portalframe"
)

// Server é o proxy. É seguro trocar a configuração com Apply enquanto ele roda.
type Server struct {
	log      *slog.Logger
	state    atomic.Pointer[state]
	limiter  *Limiter
	counters *counters
	sessions *Sessions
	conns    sync.WaitGroup
}

type state struct {
	cfg    *config.Config
	routes map[string]*config.Route
}

func New(cfg *config.Config, log *slog.Logger) *Server {
	s := &Server{
		log:      log,
		limiter:  NewLimiter(0, 0, 0),
		counters: newCounters(),
		sessions: NewSessions(),
	}
	s.Apply(cfg)
	return s
}

// Apply troca a configuração em uso. Conexões já abertas continuam como estão;
// as próximas usam as rotas novas.
func (s *Server) Apply(cfg *config.Config) {
	routes := make(map[string]*config.Route)
	for i := range cfg.Routes {
		r := &cfg.Routes[i]
		for _, h := range r.Hosts {
			routes[h] = r
		}
	}
	s.limiter.SetLimits(cfg.RateLimit.PerMinute, cfg.RateLimit.Burst, cfg.RateLimit.MaxConcurrent)
	s.state.Store(&state{cfg: cfg, routes: routes})
}

// Sessions devolve os jogadores conectados no momento.
func (s *Server) Sessions() []SessionInfo { return s.sessions.List() }

// Kick desconecta a sessão id. O jogador vê "conexão perdida": depois do
// login a conexão é criptografada e o proxy não consegue mandar uma mensagem.
func (s *Server) Kick(id uint64) bool { return s.sessions.Kick(id) }

// Serve aceita conexões em ln até ctx ser cancelado. Ao sair, fecha o
// listener e espera as conexões em andamento terminarem.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.limiter.Run(ctx)
	go func() {
		<-ctx.Done()
		ln.Close()
	}()

	var backoff time.Duration
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				s.conns.Wait()
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Erros temporários (ex.: limite de arquivos abertos): espera um pouco.
			backoff = min(max(backoff*2, 5*time.Millisecond), time.Second)
			s.log.Warn("erro ao aceitar conexão", "err", err)
			time.Sleep(backoff)
			continue
		}
		backoff = 0
		s.conns.Add(1)
		go func() {
			defer s.conns.Done()
			s.handle(ctx, c)
		}()
	}
}

// conn junta o que se sabe de uma conexão enquanto ela é roteada.
type conn struct {
	client net.Conn
	br     *bufio.Reader
	ip     string
	hs     *protocol.Handshake
	host   string
	log    *slog.Logger
}

func (s *Server) handle(ctx context.Context, client net.Conn) {
	defer client.Close()
	st := s.state.Load()
	ip := remoteIP(client.RemoteAddr())
	log := s.log.With("ip", ip)

	s.counters.add(func(st *Stats) { st.Connections++ })
	release, ok := s.limiter.Acquire(ip)
	if !ok {
		s.counters.add(func(st *Stats) { st.RateLimited++ })
		log.Debug("conexão recusada pelo limite por IP")
		return
	}
	defer release()

	// Fecha a conexão se o proxy estiver desligando antes do repasse começar.
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()

	client.SetDeadline(time.Now().Add(st.cfg.Timeouts.Handshake.Std()))
	br := bufio.NewReader(client)

	// Clientes antigos (≤1.6) mandam um ping legado começando com 0xFE.
	// Não dá para rotear porque não há hostname: só fecha.
	invalid := func() { s.counters.add(func(st *Stats) { st.Invalid++ }) }
	if b, err := br.Peek(1); err != nil || b[0] == 0xFE {
		invalid()
		return
	}

	hsPkt, err := protocol.ReadPacket(br, maxHandshakeLen)
	if err != nil {
		log.Debug("handshake inválido", "err", err)
		invalid()
		return
	}
	hs, err := protocol.ParseHandshake(hsPkt)
	if err != nil {
		log.Debug("handshake inválido", "err", err)
		invalid()
		return
	}
	c := &conn{client: client, br: br, ip: ip, hs: hs, host: hs.Hostname()}
	c.log = log.With("host", c.host)
	route := st.routes[c.host]

	switch hs.NextState {
	case protocol.StateStatus:
		s.handleStatus(c, st, route, hsPkt.Raw)
	case protocol.StateLogin, protocol.StateTransfer:
		s.handleLogin(c, st, route, hsPkt.Raw)
	default:
		c.log.Debug("next state desconhecido", "state", hs.NextState)
	}
}

// handleStatus cuida da lista de servidores (MOTD e ping).
func (s *Server) handleStatus(c *conn, st *state, route *config.Route, hsRaw []byte) {
	if route == nil {
		c.log.Debug("status para host sem rota")
		s.counters.add(func(st *Stats) { st.UnknownHost++ })
		serveStatus(c, st.cfg.UnknownHost.MOTD)
		return
	}
	s.counters.route(route.Name, func(r *RouteStats) { r.Pings++ })
	backend, err := s.dial(st, route)
	if err != nil {
		c.log.Debug("servidor offline (status)", "route", route.Name, "err", err)
		serveStatus(c, route.OfflineMOTD)
		return
	}
	s.pipe(c, route, backend, hsRaw, nil)
}

// handleLogin cuida de quem está tentando entrar no servidor.
func (s *Server) handleLogin(c *conn, st *state, route *config.Route, hsRaw []byte) {
	loginPkt, err := protocol.ReadPacket(c.br, maxLoginStartLen)
	if err != nil {
		c.log.Debug("login start inválido", "err", err)
		return
	}
	player, err := protocol.ParseLoginStart(loginPkt)
	if err != nil {
		c.log.Debug("não consegui ler o nome do jogador", "err", err)
		player = "?"
	}
	log := c.log.With("player", player)

	if route == nil {
		log.Info("tentativa de entrar por host sem rota")
		s.counters.add(func(st *Stats) { st.UnknownHost++ })
		protocol.WriteLoginDisconnect(c.client, st.cfg.UnknownHost.KickMessage)
		return
	}
	backend, err := s.dial(st, route)
	if err != nil {
		log.Warn("servidor offline", "route", route.Name, "backend", route.Backend, "err", err)
		s.counters.route(route.Name, func(r *RouteStats) { r.Offline++ })
		protocol.WriteLoginDisconnect(c.client, route.OfflineKick)
		return
	}

	sess := &Session{
		Player: player, IP: c.ip, Host: c.host, Route: route.Name,
		Backend: route.Backend, Started: time.Now(),
		kick: func() { c.client.Close(); backend.Close() },
	}
	s.counters.route(route.Name, func(r *RouteStats) { r.Logins++ })
	s.sessions.add(sess)
	log.Info("jogador entrou", "route", route.Name, "backend", route.Backend)
	s.pipe(c, route, backend, append(hsRaw, loginPkt.Raw...), sess)
	s.sessions.remove(sess.ID, func() {
		s.counters.route(sess.Route, func(r *RouteStats) {
			r.BytesIn += sess.bytesIn.Load()
			r.BytesOut += sess.bytesOut.Load()
		})
	})
	log.Info("jogador saiu", "route", route.Name,
		"duracao", time.Since(sess.Started).Round(time.Second),
		"bytes_in", sess.bytesIn.Load(), "bytes_out", sess.bytesOut.Load())
}

func (s *Server) dial(st *state, route *config.Route) (net.Conn, error) {
	return net.DialTimeout("tcp", route.Backend, st.cfg.Timeouts.Dial.Std())
}

// pipe envia ao servidor o que já foi lido (prefix) e depois copia os bytes
// nos dois sentidos até um dos lados fechar.
func (s *Server) pipe(c *conn, route *config.Route, backend net.Conn, prefix []byte, sess *Session) {
	defer backend.Close()
	c.client.SetDeadline(time.Time{})

	if route.ProxyProtocol {
		src, _ := c.client.RemoteAddr().(*net.TCPAddr)
		dst, _ := c.client.LocalAddr().(*net.TCPAddr)
		if src != nil && dst != nil {
			if _, err := backend.Write(proxyV2Header(src, dst)); err != nil {
				return
			}
		}
	}
	if _, err := backend.Write(prefix); err != nil {
		return
	}
	if sess != nil {
		sess.bytesIn.Add(int64(len(prefix)))
	}

	var toBackend, toClient io.Writer = backend, c.client
	if sess != nil {
		toBackend = countingWriter{backend, &sess.bytesIn}
		toClient = countingWriter{c.client, &sess.bytesOut}
	}

	done := make(chan struct{}, 2)
	go func() {
		io.Copy(toBackend, c.br) // c.br ainda pode ter bytes já lidos do cliente
		done <- struct{}{}
	}()
	go func() {
		io.Copy(toClient, backend)
		done <- struct{}{}
	}()
	<-done
	// Um lado fechou: fecha os dois para a outra cópia terminar também.
	c.client.Close()
	backend.Close()
	<-done
}

// serveStatus responde à lista de servidores sem um servidor de verdade por trás.
func serveStatus(c *conn, motd string) {
	// Status Request (0x00, vazio)
	if p, err := protocol.ReadPacket(c.br, 64); err != nil || p.ID != 0x00 {
		return
	}
	if err := protocol.WriteStatusResponse(c.client, versionName, c.hs.ProtocolVersion, motd); err != nil {
		return
	}
	// Ping Request (0x01, long): responde com o mesmo valor
	if p, err := protocol.ReadPacket(c.br, 64); err == nil && p.ID == 0x01 {
		protocol.WritePong(c.client, p.Data)
	}
}

func remoteIP(a net.Addr) string {
	if t, ok := a.(*net.TCPAddr); ok {
		return t.IP.String()
	}
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return host
}
