package protocol

import (
	"bufio"
	"bytes"
	"testing"
)

func TestVarIntRoundTrip(t *testing.T) {
	for _, v := range []int32{0, 1, 127, 128, 255, 25565, 2097151, 2147483647, -1, -2147483648} {
		b := AppendVarInt(nil, v)
		got, err := ReadVarInt(bytes.NewReader(b))
		if err != nil || got != v {
			t.Fatalf("varint %d: got %d err %v (bytes %x)", v, got, err, b)
		}
	}
}

func TestVarIntTooBig(t *testing.T) {
	_, err := ReadVarInt(bytes.NewReader([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x01}))
	if err != ErrVarIntTooBig {
		t.Fatalf("esperava ErrVarIntTooBig, veio %v", err)
	}
}

func TestHandshakeParseAndHostname(t *testing.T) {
	cases := map[string]string{
		"server1.example.com":             "server1.example.com",
		"Server1.ExAmple.COM.":            "server1.example.com",
		"server1.example.com\x00FML\x00":  "server1.example.com",
		"server1.example.com\x00FML3\x00": "server1.example.com",
	}
	for addr, want := range cases {
		in := &Handshake{ProtocolVersion: 769, Address: addr, Port: 25565, NextState: StateLogin}
		p, err := ReadPacket(bufio.NewReader(bytes.NewReader(in.Encode())), 1024)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(p.Raw, in.Encode()) {
			t.Fatalf("Raw não confere com os bytes originais")
		}
		h, err := ParseHandshake(p)
		if err != nil {
			t.Fatal(err)
		}
		if *h != *in {
			t.Fatalf("handshake %+v != %+v", h, in)
		}
		if got := h.Hostname(); got != want {
			t.Fatalf("Hostname(%q) = %q, queria %q", addr, got, want)
		}
	}
}

func TestReadPacketRejectsHugeLength(t *testing.T) {
	b := AppendVarInt(nil, 1<<20)
	if _, err := ReadPacket(bufio.NewReader(bytes.NewReader(b)), 1024); err == nil {
		t.Fatal("esperava erro para pacote gigante")
	}
}

func TestParseLoginStart(t *testing.T) {
	data := AppendString(nil, "Steve")
	data = append(data, make([]byte, 16)...) // UUID (1.20.2+)
	p, err := ReadPacket(bufio.NewReader(bytes.NewReader(EncodePacket(0x00, data))), 1024)
	if err != nil {
		t.Fatal(err)
	}
	name, err := ParseLoginStart(p)
	if err != nil || name != "Steve" {
		t.Fatalf("name=%q err=%v", name, err)
	}
}
