package proxy

import (
	"encoding/binary"
	"net"
)

var proxyV2Signature = []byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}

// proxyV2Header monta o cabeçalho PROXY protocol v2 (TCP) informando ao
// servidor de destino o IP e a porta reais do jogador.
func proxyV2Header(src, dst *net.TCPAddr) []byte {
	h := append([]byte{}, proxyV2Signature...)
	h = append(h, 0x21) // versão 2, comando PROXY
	s4, d4 := src.IP.To4(), dst.IP.To4()
	if s4 != nil && d4 != nil {
		h = append(h, 0x11, 0x00, 12) // TCP sobre IPv4, 12 bytes de endereços
		h = append(h, s4...)
		h = append(h, d4...)
	} else {
		h = append(h, 0x21, 0x00, 36) // TCP sobre IPv6, 36 bytes de endereços
		h = append(h, src.IP.To16()...)
		h = append(h, dst.IP.To16()...)
	}
	h = binary.BigEndian.AppendUint16(h, uint16(src.Port))
	h = binary.BigEndian.AppendUint16(h, uint16(dst.Port))
	return h
}
