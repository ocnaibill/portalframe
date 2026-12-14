package protocol

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Valores de "next state" do Handshake.
const (
	StateStatus   = 1 // lista de servidores (MOTD, jogadores)
	StateLogin    = 2 // entrar no servidor
	StateTransfer = 3 // entrar via pacote Transfer (1.20.5+)
)

// Handshake é o primeiro pacote que o cliente envia (ID 0x00).
type Handshake struct {
	ProtocolVersion int32
	Address         string // exatamente como veio, incluindo sufixos de Forge etc.
	Port            uint16
	NextState       int32
}

// ParseHandshake interpreta um pacote de Handshake.
func ParseHandshake(p *Packet) (*Handshake, error) {
	if p.ID != 0x00 {
		return nil, fmt.Errorf("protocol: esperava handshake (0x00), veio 0x%02x", p.ID)
	}
	f := newFieldReader(p.Data)
	var h Handshake
	var err error
	if h.ProtocolVersion, err = f.varInt(); err != nil {
		return nil, err
	}
	if h.Address, err = f.string(255); err != nil {
		return nil, err
	}
	if h.Port, err = f.uint16(); err != nil {
		return nil, err
	}
	if h.NextState, err = f.varInt(); err != nil {
		return nil, err
	}
	return &h, nil
}

// Hostname devolve o endereço normalizado para roteamento: sem os sufixos
// que mods/proxies colocam depois de um \0 (ex.: "\0FML\0" do Forge), sem o
// ponto final de FQDN e em minúsculas.
func (h *Handshake) Hostname() string {
	addr := h.Address
	if i := strings.IndexByte(addr, 0); i >= 0 {
		addr = addr[:i]
	}
	addr = strings.TrimSuffix(addr, ".")
	return strings.ToLower(addr)
}

// Encode monta o pacote de Handshake (útil em testes e para clientes).
func (h *Handshake) Encode() []byte {
	data := AppendVarInt(nil, h.ProtocolVersion)
	data = AppendString(data, h.Address)
	data = binary.BigEndian.AppendUint16(data, h.Port)
	data = AppendVarInt(data, h.NextState)
	return EncodePacket(0x00, data)
}

// ParseLoginStart extrai o nome do jogador do pacote Login Start (0x00 no
// estado de login). Só o nome é lido: os campos seguintes mudam entre versões.
func ParseLoginStart(p *Packet) (string, error) {
	if p.ID != 0x00 {
		return "", fmt.Errorf("protocol: esperava login start (0x00), veio 0x%02x", p.ID)
	}
	return newFieldReader(p.Data).string(16)
}
