package protocol

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// ErrPacketSize indica um pacote com tamanho declarado inválido ou maior que o permitido.
var ErrPacketSize = errors.New("protocol: tamanho de pacote inválido")

// Packet é um pacote não comprimido, como chega antes do login terminar.
type Packet struct {
	ID   int32
	Data []byte // conteúdo depois do ID
	Raw  []byte // bytes exatos lidos da conexão (tamanho + ID + dados), para reenviar
}

// ReadPacket lê um pacote inteiro. maxLen limita o tamanho aceito, o que
// protege o proxy de clientes que declaram pacotes gigantes.
func ReadPacket(r *bufio.Reader, maxLen int) (*Packet, error) {
	length, err := ReadVarInt(r)
	if err != nil {
		return nil, err
	}
	if length <= 0 || int(length) > maxLen {
		return nil, fmt.Errorf("%w: %d", ErrPacketSize, length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	br := bytes.NewReader(payload)
	id, err := ReadVarInt(br)
	if err != nil {
		return nil, err
	}
	raw := AppendVarInt(make([]byte, 0, len(payload)+5), length)
	raw = append(raw, payload...)
	return &Packet{ID: id, Data: payload[len(payload)-br.Len():], Raw: raw}, nil
}

// EncodePacket monta um pacote completo (tamanho + ID + dados).
func EncodePacket(id int32, data []byte) []byte {
	payload := AppendVarInt(nil, id)
	payload = append(payload, data...)
	out := AppendVarInt(make([]byte, 0, len(payload)+5), int32(len(payload)))
	return append(out, payload...)
}

// WritePacket escreve um pacote completo em w.
func WritePacket(w io.Writer, id int32, data []byte) error {
	_, err := w.Write(EncodePacket(id, data))
	return err
}

// fieldReader lê os campos de dentro de um pacote.
type fieldReader struct{ *bytes.Reader }

func newFieldReader(b []byte) fieldReader { return fieldReader{bytes.NewReader(b)} }

func (f fieldReader) varInt() (int32, error) { return ReadVarInt(f) }

// string lê uma String com no máximo maxChars caracteres (até 4 bytes cada em UTF-8).
func (f fieldReader) string(maxChars int) (string, error) {
	n, err := f.varInt()
	if err != nil {
		return "", err
	}
	if n < 0 || int(n) > maxChars*4 || int(n) > f.Len() {
		return "", fmt.Errorf("protocol: string com tamanho inválido (%d)", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(f, b); err != nil {
		return "", err
	}
	return string(b), nil
}

func (f fieldReader) uint16() (uint16, error) {
	var b [2]byte
	if _, err := io.ReadFull(f, b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b[:]), nil
}
