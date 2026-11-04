package osc

import "unicode/utf8"

// Scanner extracts OSC 0 and OSC 2 titles from a byte stream.
//
// It exists because x/ansi treats any raw 0x9C inside a string payload as the
// 8-bit ST terminator, which truncates UTF-8 text: ✳ is E2 9C B3, so every
// Claude Code idle title arrives as a single stray byte.
type Scanner struct {
	buf        []byte
	inOSC      bool
	escPending bool
}

// Feed consumes bytes and calls emit for each title it completes.
func (s *Scanner) Feed(p []byte, emit func(title string)) {
	for i := 0; i < len(p); i++ {
		b := p[i]
		if !s.inOSC {
			if s.escPending {
				s.escPending = false
				if b == ']' {
					s.inOSC = true
					s.buf = s.buf[:0]
				}
				continue
			}
			if b == 0x1b {
				s.escPending = true
			}
			continue
		}
		switch b {
		case 0x07:
			s.flush(emit)
		case 0x1b:
			if i+1 < len(p) && p[i+1] == '\\' {
				s.flush(emit)
				i++
			} else {
				s.buf = append(s.buf, b)
			}
		default:
			s.buf = append(s.buf, b)
		}
	}
}

func (s *Scanner) flush(emit func(string)) {
	s.inOSC = false
	payload := s.buf
	sep := -1
	for i := 0; i < len(payload) && i < 4; i++ {
		if payload[i] == ';' {
			sep = i
			break
		}
	}
	if sep < 0 {
		return
	}
	if ps := string(payload[:sep]); ps != "0" && ps != "2" {
		return
	}
	text := payload[sep+1:]
	if !utf8.Valid(text) {
		return
	}
	emit(string(text))
}
