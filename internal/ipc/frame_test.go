package ipc

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	buf := &bytes.Buffer{}
	if err := WriteFrame(buf, Frame{Type: TypeOutput, Payload: []byte("hello")}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFrame(buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != TypeOutput || string(got.Payload) != "hello" {
		t.Fatalf("got %+v", got)
	}
}

func TestFrameRejectsOversize(t *testing.T) {
	buf := bytes.NewBuffer([]byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0})
	if _, err := ReadFrame(buf); err == nil {
		t.Fatal("oversize frame accepted")
	}
}

func TestNewFrameTypesRoundTrip(t *testing.T) {
	for _, typ := range []Type{TypeWelcome, TypeAck, TypeAttention, TypeClaim, TypeRPC} {
		buf := &bytes.Buffer{}
		if err := WriteFrame(buf, Frame{Type: typ, Payload: []byte("x")}); err != nil {
			t.Fatal(err)
		}
		got, err := ReadFrame(buf)
		if err != nil || got.Type != typ {
			t.Fatalf("type %d: got %+v err %v", typ, got, err)
		}
	}
}

func TestProtocolVersionIsNegotiated(t *testing.T) {
	c, s, err := Negotiate(2, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if c != 2 || s != 2 {
		t.Fatalf("got %d/%d, want 2/2", c, s)
	}
	if _, _, err := Negotiate(9, 9, 3); err == nil {
		t.Fatal("incompatible versions accepted")
	}
}

// A payload past the limit cannot be framed: the length field is 32 bits and a
// short header would desynchronise the peer. encode must refuse rather than write
// something a reader would misparse.
func TestEncodeRefusesAnOversizedPayload(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("encode accepted a payload past MaxPayload")
		}
	}()
	_ = encode(Frame{Type: TypeRPC, Payload: make([]byte, MaxPayload+1)})
}

// The boundary itself is legal: the cap is a maximum, not an exclusive bound.
func TestEncodeAcceptsExactlyTheLimit(t *testing.T) {
	out := encode(Frame{Type: TypeRPC, Payload: make([]byte, MaxPayload)})
	if got := binary.BigEndian.Uint32(out[0:4]); got != MaxPayload {
		t.Fatalf("length = %d, want %d", got, MaxPayload)
	}
}
