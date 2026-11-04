package ipc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

type Type uint8

// Numbers only ever get appended: a debugging tool built against an older
// build must keep decoding the frames it already knew.
const (
	TypeHello Type = iota + 1
	TypeSpawn
	TypeAttach
	TypeSnapshot
	TypeOutput
	TypeInput
	TypeResize
	TypeKill
	TypeList
	TypeExit
	TypeError
	TypeWelcome
	TypeAck
	TypeAttention
	TypeClaim
	TypeTitle
	// TypeRPC carries a control-plane request or response payload; the terminal
	// data plane keeps its own binary frames.
	TypeRPC
)

// ProtocolVersion is bumped when a frame's meaning changes, never when one is
// added.
const ProtocolVersion = 2

// Negotiate intersects the client's accepted range with ours and returns the
// highest version both sides accept.
func Negotiate(clientMin, clientMax, serverMax uint8) (uint8, uint8, error) {
	if clientMin > serverMax || clientMax < ProtocolVersion {
		return 0, 0, fmt.Errorf("ipc: protocol %d..%d unsupported (want <= %d)",
			clientMin, clientMax, serverMax)
	}
	max := clientMax
	if max > serverMax {
		max = serverMax
	}
	return max, max, nil
}

// MaxPayload bounds one frame: a client that asks for more is either broken or
// hostile, and an unbounded read is how a daemon runs out of memory.
const MaxPayload = 4 << 20

type Frame struct {
	Type    Type
	Flags   uint8
	Payload []byte
}

const headerSize = 8

func WriteFrame(w io.Writer, f Frame) error {
	if len(f.Payload) > MaxPayload {
		return errors.New("ipc: payload too large")
	}
	_, err := w.Write(encode(f))
	return err
}

// encode writes one frame. It panics on an oversized payload: the length field
// cannot express it, and a short header would desynchronise the peer's stream
// rather than fail the one call.
func encode(f Frame) []byte {
	if len(f.Payload) > MaxPayload {
		panic(fmt.Sprintf("ipc: payload of %d bytes exceeds the %d byte limit",
			len(f.Payload), MaxPayload))
	}
	b := make([]byte, headerSize+len(f.Payload))
	binary.BigEndian.PutUint32(b[0:4], uint32(len(f.Payload)))
	b[4] = byte(f.Type)
	b[5] = f.Flags
	copy(b[headerSize:], f.Payload)
	return b
}

func ReadFrame(r io.Reader) (Frame, error) {
	hdr := make([]byte, headerSize)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return Frame{}, err
	}
	size := binary.BigEndian.Uint32(hdr[0:4])
	if size > MaxPayload {
		return Frame{}, errors.New("ipc: frame too large")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, err
	}
	return Frame{Type: Type(hdr[4]), Flags: hdr[5], Payload: payload}, nil
}
