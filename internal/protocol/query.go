package protocol

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// ServerStatus é o que um servidor responde na lista de servidores.
type ServerStatus struct {
	Version       string        `json:"version"`
	Protocol      int32         `json:"protocol"`
	PlayersOnline int           `json:"players_online"`
	PlayersMax    int           `json:"players_max"`
	Sample        []string      `json:"sample,omitempty"`
	MOTD          string        `json:"motd"` // texto com códigos §
	Latency       time.Duration `json:"-"`
	LatencyMS     int64         `json:"latency_ms"`
}

// QueryStatus faz o mesmo ping que o cliente faz na lista de servidores.
// host é o endereço informado no handshake (alguns servidores usam para
// escolher o MOTD); addr é para onde conectar (ip:porta).
func QueryStatus(ctx context.Context, addr, host string) (*ServerStatus, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}

	port := uint16(25565)
	if _, p, err := net.SplitHostPort(addr); err == nil {
		if n, err := strconv.Atoi(p); err == nil {
			port = uint16(n)
		}
	}
	hs := (&Handshake{ProtocolVersion: -1, Address: host, Port: port, NextState: StateStatus}).Encode()
	start := time.Now()
	if _, err := c.Write(append(hs, EncodePacket(0x00, nil)...)); err != nil {
		return nil, err
	}
	br := bufio.NewReader(c)
	p, err := ReadPacket(br, 1<<20)
	if err != nil {
		return nil, err
	}
	if p.ID != 0x00 {
		return nil, fmt.Errorf("protocol: resposta de status inesperada 0x%02x", p.ID)
	}
	body, err := newFieldReader(p.Data).string(1 << 18)
	if err != nil {
		return nil, err
	}
	st, err := parseStatusJSON(body)
	if err != nil {
		return nil, err
	}

	// Ping para medir a latência (opcional: se falhar, fica a do status).
	st.Latency = time.Since(start)
	pingStart := time.Now()
	if err := WritePacket(c, 0x01, binary.BigEndian.AppendUint64(nil, uint64(pingStart.UnixMilli()))); err == nil {
		if pong, err := ReadPacket(br, 64); err == nil && pong.ID == 0x01 {
			st.Latency = time.Since(pingStart)
		}
	}
	st.LatencyMS = st.Latency.Milliseconds()
	return st, nil
}

func parseStatusJSON(body string) (*ServerStatus, error) {
	var raw struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int32  `json:"protocol"`
		} `json:"version"`
		Players struct {
			Max    int `json:"max"`
			Online int `json:"online"`
			Sample []struct {
				Name string `json:"name"`
			} `json:"sample"`
		} `json:"players"`
		Description json.RawMessage `json:"description"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return nil, fmt.Errorf("protocol: status com JSON inválido: %w", err)
	}
	st := &ServerStatus{
		Version:       raw.Version.Name,
		Protocol:      raw.Version.Protocol,
		PlayersOnline: raw.Players.Online,
		PlayersMax:    raw.Players.Max,
		MOTD:          ChatToLegacy(raw.Description),
	}
	for _, s := range raw.Players.Sample {
		st.Sample = append(st.Sample, s.Name)
	}
	return st, nil
}

var colorCodes = map[string]string{
	"black": "0", "dark_blue": "1", "dark_green": "2", "dark_aqua": "3",
	"dark_red": "4", "dark_purple": "5", "gold": "6", "gray": "7",
	"dark_gray": "8", "blue": "9", "green": "a", "aqua": "b",
	"red": "c", "light_purple": "d", "yellow": "e", "white": "f",
}

// ChatToLegacy converte um componente de chat (string ou objeto JSON) para
// texto com códigos §, que é o formato que o painel sabe mostrar.
func ChatToLegacy(raw json.RawMessage) string {
	var sb strings.Builder
	var walk func(json.RawMessage)
	walk = func(m json.RawMessage) {
		var s string
		if json.Unmarshal(m, &s) == nil {
			sb.WriteString(s)
			return
		}
		var arr []json.RawMessage
		if json.Unmarshal(m, &arr) == nil {
			for _, e := range arr {
				walk(e)
			}
			return
		}
		var obj struct {
			Text          string            `json:"text"`
			Color         string            `json:"color"`
			Bold          bool              `json:"bold"`
			Italic        bool              `json:"italic"`
			Underlined    bool              `json:"underlined"`
			Strikethrough bool              `json:"strikethrough"`
			Extra         []json.RawMessage `json:"extra"`
		}
		if json.Unmarshal(m, &obj) != nil {
			return
		}
		if code, ok := colorCodes[obj.Color]; ok {
			sb.WriteString("§" + code)
		}
		if obj.Bold {
			sb.WriteString("§l")
		}
		if obj.Italic {
			sb.WriteString("§o")
		}
		if obj.Underlined {
			sb.WriteString("§n")
		}
		if obj.Strikethrough {
			sb.WriteString("§m")
		}
		sb.WriteString(obj.Text)
		for _, e := range obj.Extra {
			walk(e)
		}
	}
	walk(raw)
	return sb.String()
}
