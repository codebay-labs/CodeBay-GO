package journal

import "sync"

// Ring is a bounded byte buffer addressed by absolute offsets: offset 0 is the
// first byte the session ever produced, not the first byte still retained.
//
// Synchronized internally: a PTY pump appends while a reader asks for a range,
// and a caller that had to remember a lock would eventually forget it.
type Ring struct {
	mu    sync.RWMutex
	buf   []byte
	start int64 // absolute offset of buf[0]
}

func NewRing(capacity int) *Ring {
	return &Ring{buf: make([]byte, 0, capacity)}
}

// Start is the absolute offset of the oldest byte still retained.
func (r *Ring) Start() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.start
}

// End is the absolute offset just past the newest byte.
func (r *Ring) End() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.start + int64(len(r.buf))
}

func (r *Ring) Append(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	over := len(r.buf) + len(p) - cap(r.buf)
	if over > 0 {
		if over >= len(r.buf) {
			r.buf = r.buf[:0]
			r.start += int64(over)
		} else {
			r.buf = append(r.buf[:0], r.buf[over:]...)
			r.start += int64(over)
		}
	}
	r.buf = append(r.buf, p...)
}

// Range returns a copy of the bytes in [from, to), or nil when any of it has
// been dropped or is not there yet. A copy, because the caller keeps it after
// the ring has moved on.
func (r *Ring) Range(from, to int64) []byte {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if from < r.start || to > r.start+int64(len(r.buf)) || from > to {
		return nil
	}
	return append([]byte(nil), r.buf[from-r.start:to-r.start]...)
}

// Len is how many bytes are retained.
func (r *Ring) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.buf)
}
