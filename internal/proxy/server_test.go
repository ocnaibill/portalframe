package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ocnaibill/portalframe/internal/bans"
	"github.com/ocnaibill/portalframe/internal/config"
	"github.com/ocnaibill/portalframe/internal/history"
	"github.com/ocnaibill/portalframe/internal/protocol"
)

// fakeBackend aceita uma conexão, guarda os bytes recebidos e devolve "pong:"
// + o que vier depois do handshake e login, para testar o caminho de volta.
type fakeBackend struct {
	ln       net.Listener
	received chan []byte
}

func newFakeBackend(t *testing.T, prefixLen int) *fakeBackend {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBackend{ln: ln, received: make(chan []byte, 1)}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, prefixLen)
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}
		b.received <- buf
		extra := make([]byte, 4)
		if _, err := io.ReadFull(c, extra); err != nil {
			return
		}
		c.Write(append([]byte("pong:"), extra...))
		io.Copy(io.Discard, c) // segura a conexão aberta até o cliente fechar
	}()
	t.Cleanup(func() { ln.Close() })
	return b
}

func startProxy(t *testing.T, yaml string) (addr string, srv *Server) {
	t.Helper()
	cfg, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv = New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return ln.Addr().String(), srv
}

func handshake(host string, next int32) []byte {
	return (&protocol.Handshake{ProtocolVersion: 769, Address: host, Port: 25565, NextState: next}).Encode()
}

func loginStart(name string) []byte {
	data := protocol.AppendString(nil, name)
	data = append(data, make([]byte, 16)...)
	return protocol.EncodePacket(0x00, data)
}

func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { c.Close() })
	return c
}

func TestRoutesLoginByHostname(t *testing.T) {
	hs := handshake("Server1.Test\x00FML3\x00", protocol.StateLogin)
	login := loginStart("Steve")
	b1 := newFakeBackend(t, len(hs)+len(login))
	b2 := newFakeBackend(t, 1) // não deveria receber nada

	addr, srv := startProxy(t, `
listen: 127.0.0.1:0
routes:
  - name: s1
    hosts: [server1.test]
    backend: `+b1.ln.Addr().String()+`
  - name: s2
    hosts: [server2.test]
    backend: `+b2.ln.Addr().String()+`
`)
	c := dial(t, addr)
	// Tudo num write só: o proxy precisa repassar o que sobrou no buffer.
	c.Write(append(append(append([]byte{}, hs...), login...), "ping"...))

	select {
	case got := <-b1.received:
		if !bytes.Equal(got, append(append([]byte{}, hs...), login...)) {
			t.Fatalf("backend recebeu bytes diferentes do que o cliente mandou")
		}
	case <-b2.received:
		t.Fatal("conexão foi para o backend errado")
	case <-time.After(3 * time.Second):
		t.Fatal("backend não recebeu nada")
	}

	reply := make([]byte, 9)
	if _, err := io.ReadFull(c, reply); err != nil || string(reply) != "pong:ping" {
		t.Fatalf("resposta %q err %v", reply, err)
	}

	sessions := srv.Sessions()
	if len(sessions) != 1 || sessions[0].Player != "Steve" || sessions[0].Route != "s1" {
		t.Fatalf("sessões: %+v", sessions)
	}

	st := srv.Stats()
	open := st.Routes["s1"]
	if st.Connections != 1 || open.Logins != 1 || open.BytesIn < int64(len(hs)+len(login)) || open.BytesOut != 9 {
		t.Fatalf("contadores com a sessão aberta: %+v", st)
	}

	// Quando o jogador sai, quem espera em Changed é avisado e os bytes
	// continuam somados (agora nos contadores, não na sessão).
	changed := srv.Changed()
	c.Close()
	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("Changed não avisou a saída")
	}
	if got := srv.Stats().Routes["s1"]; got.BytesIn != open.BytesIn || got.BytesOut != open.BytesOut {
		t.Fatalf("bytes mudaram ao fechar: antes %+v depois %+v", open, got)
	}
}

func readStatus(t *testing.T, c net.Conn) string {
	t.Helper()
	c.Write(protocol.EncodePacket(0x00, nil))
	c.Write(protocol.EncodePacket(0x01, []byte{1, 2, 3, 4, 5, 6, 7, 8}))
	br := bufio.NewReader(c)
	p, err := protocol.ReadPacket(br, 1<<16)
	if err != nil || p.ID != 0x00 {
		t.Fatalf("status response: %v", err)
	}
	n, _ := protocol.ReadVarInt(bytes.NewReader(p.Data))
	body := p.Data[len(p.Data)-int(n):]
	var resp struct {
		Description struct{ Text string } `json:"description"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	pong, err := protocol.ReadPacket(br, 64)
	if err != nil || pong.ID != 0x01 || !bytes.Equal(pong.Data, []byte{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Fatalf("pong inválido: %+v %v", pong, err)
	}
	return resp.Description.Text
}

func TestStatusUnknownHostAndOffline(t *testing.T) {
	// Porta fechada: pega uma livre e fecha.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().String()
	ln.Close()

	addr, srv := startProxy(t, `
unknown_host:
  motd: "desconhecido"
routes:
  - hosts: [off.test]
    backend: `+dead+`
    offline_motd: "dormindo"
`)
	c := dial(t, addr)
	c.Write(handshake("nada.test", protocol.StateStatus))
	if got := readStatus(t, c); got != "desconhecido" {
		t.Fatalf("motd = %q", got)
	}

	c = dial(t, addr)
	c.Write(handshake("off.test", protocol.StateStatus))
	if got := readStatus(t, c); got != "dormindo" {
		t.Fatalf("motd = %q", got)
	}

	st := srv.Stats()
	var pings int64
	for _, r := range st.Routes {
		pings += r.Pings
	}
	if st.UnknownHost != 1 || pings != 1 {
		t.Fatalf("contadores: %+v", st)
	}
}

func TestLoginOfflineGetsKicked(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().String()
	ln.Close()

	addr, _ := startProxy(t, `
routes:
  - hosts: [off.test]
    backend: `+dead+`
    offline_kick: "volta mais tarde"
`)
	c := dial(t, addr)
	c.Write(append(handshake("off.test", protocol.StateLogin), loginStart("Steve")...))
	p, err := protocol.ReadPacket(bufio.NewReader(c), 1<<16)
	if err != nil || p.ID != 0x00 || !strings.Contains(string(p.Data), "volta mais tarde") {
		t.Fatalf("kick inválido: %+v %v", p, err)
	}
}

func TestProxyProtocolHeader(t *testing.T) {
	hs := handshake("pp.test", protocol.StateLogin)
	login := loginStart("Steve")
	b := newFakeBackend(t, 28+len(hs)+len(login)) // 16 de cabeçalho + 12 de endereços IPv4
	addr, _ := startProxy(t, `
routes:
  - hosts: [pp.test]
    backend: `+b.ln.Addr().String()+`
    proxy_protocol: true
`)
	c := dial(t, addr)
	c.Write(append(append(hs, login...), "ping"...))
	got := <-b.received
	if !bytes.Equal(got[:12], proxyV2Signature) || got[13] != 0x11 {
		t.Fatalf("cabeçalho PROXY inválido: %x", got[:16])
	}
	if !bytes.Equal(got[16:20], []byte{127, 0, 0, 1}) {
		t.Fatalf("IP de origem errado: %v", got[16:20])
	}
	if !bytes.Equal(got[28:], append(hs, login...)) {
		t.Fatal("dados depois do cabeçalho não conferem")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := NewLimiter(60, 2, 0) // 1 por segundo, rajada de 2
	l.now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		if _, ok := l.Acquire("1.1.1.1"); !ok {
			t.Fatalf("conexão %d deveria passar", i)
		}
	}
	if _, ok := l.Acquire("1.1.1.1"); ok {
		t.Fatal("terceira conexão seguida deveria ser barrada")
	}
	if _, ok := l.Acquire("2.2.2.2"); !ok {
		t.Fatal("outro IP não deveria ser afetado")
	}
	now = now.Add(time.Second)
	if _, ok := l.Acquire("1.1.1.1"); !ok {
		t.Fatal("depois de 1s deveria ter uma ficha nova")
	}

	l = NewLimiter(0, 0, 1)
	release, ok := l.Acquire("1.1.1.1")
	if !ok {
		t.Fatal("primeira conexão deveria passar")
	}
	if _, ok := l.Acquire("1.1.1.1"); ok {
		t.Fatal("segunda simultânea deveria ser barrada")
	}
	release()
	release() // chamar duas vezes não pode quebrar a contagem
	if _, ok := l.Acquire("1.1.1.1"); !ok {
		t.Fatal("depois de liberar deveria passar")
	}
	if _, ok := l.Acquire("1.1.1.1"); ok {
		t.Fatal("release duplo não pode liberar vaga extra")
	}
}

func TestBansAndHistory(t *testing.T) {
	hs := handshake("server1.test", protocol.StateLogin)
	login := loginStart("Steve")
	b1 := newFakeBackend(t, len(hs)+len(login))
	addr, srv := startProxy(t, `
listen: 127.0.0.1:0
routes:
  - name: s1
    hosts: [server1.test]
    backend: `+b1.ln.Addr().String()+`
`)
	bl := bans.NewMemory()
	hist := history.NewMemory()
	srv.SetBans(bl)
	srv.SetHistory(hist)

	// Nick banido: recebe a mensagem e não chega ao servidor.
	if _, err := bl.Add(bans.KindNick, "Griefer", "quebrou a vila", "", 0); err != nil {
		t.Fatal(err)
	}
	c := dial(t, addr)
	c.Write(append(append([]byte{}, handshake("server1.test", protocol.StateLogin)...), loginStart("griefer")...))
	pkt, err := protocol.ReadPacket(bufio.NewReader(c), 64*1024)
	if err != nil || pkt.ID != 0x00 || !strings.Contains(string(pkt.Data), "quebrou a vila") {
		t.Fatalf("kick do ban: %v %q", err, pkt.Data)
	}

	// IP banido: a lista de servidores nem responde.
	ipBan, _ := bl.Add(bans.KindIP, "127.0.0.0/8", "", "", 0)
	c2 := dial(t, addr)
	c2.Write(append(handshake("server1.test", protocol.StateStatus), protocol.EncodePacket(0x00, nil)...))
	if _, err := protocol.ReadPacket(bufio.NewReader(c2), 64*1024); err == nil {
		t.Fatal("IP banido recebeu o status")
	}
	bl.Remove(ipBan.ID)

	// Jogador normal, desconectado pelo painel: vai para o histórico com o motivo.
	c3 := dial(t, addr)
	c3.Write(append(append(append([]byte{}, hs...), login...), "ping"...))
	<-b1.received
	io.ReadFull(c3, make([]byte, 9))
	ch := srv.Changed()
	if !srv.Kick(srv.Sessions()[0].ID, "desconectado pelo painel") {
		t.Fatal("Kick falhou")
	}
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("sessão não fechou")
	}
	deadline := time.Now().Add(3 * time.Second)
	var evs []history.Event
	for time.Now().Before(deadline) {
		if evs, _ = hist.Query(history.Filter{}); len(evs) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(evs) != 2 {
		t.Fatalf("histórico: %+v", evs)
	}
	played, banned := evs[0], evs[1]
	if played.Outcome != history.OutcomePlayed || played.Player != "Steve" || played.Route != "s1" || played.Reason != "desconectado pelo painel" || played.BytesIn == 0 {
		t.Fatalf("evento da sessão: %+v", played)
	}
	if banned.Outcome != history.OutcomeBanned || banned.Player != "griefer" || !strings.Contains(banned.Reason, "quebrou a vila") {
		t.Fatalf("evento do ban: %+v", banned)
	}
	if st := srv.Stats(); st.Banned != 2 {
		t.Fatalf("Banned = %d", st.Banned)
	}
}
