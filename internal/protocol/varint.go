// Package protocol implementa o mínimo do protocolo do Minecraft Java
// necessário para rotear conexões: VarInt, pacotes, Handshake, Login Start
// e as respostas que o proxy gera sozinho (status, pong e disconnect).
package protocol

import (
	"errors"
	"io"
)

// ErrVarIntTooBig indica um VarInt com mais de 5 bytes (inválido).
var ErrVarIntTooBig = errors.New("protocol: varint muito grande")

// ReadVarInt lê um VarInt (LEB128 de 32 bits, como o Minecraft usa).
func ReadVarInt(r io.ByteReader) (int32, error) {
	var value uint32
	for i := 0; i < 5; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		value |= uint32(b&0x7F) << (7 * i)
		if b&0x80 == 0 {
			return int32(value), nil
		}
	}
	return 0, ErrVarIntTooBig
}

// AppendVarInt acrescenta v codificado como VarInt ao final de buf.
func AppendVarInt(buf []byte, v int32) []byte {
	u := uint32(v)
	for u&^0x7F != 0 {
		buf = append(buf, byte(u&0x7F|0x80))
		u >>= 7
	}
	return append(buf, byte(u))
}

// AppendString acrescenta uma String do protocolo (VarInt de tamanho + UTF-8).
func AppendString(buf []byte, s string) []byte {
	buf = AppendVarInt(buf, int32(len(s)))
	return append(buf, s...)
}
