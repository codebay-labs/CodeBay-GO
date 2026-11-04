package main

import (
	"fmt"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
)

type pipe struct {
	mu  sync.Mutex
	buf []byte
}

func (p *pipe) Read(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buf) == 0 {
		return 0, nil
	}
	n := copy(b, p.buf)
	p.buf = p.buf[n:]
	return n, nil
}

func (p *pipe) Write(b []byte) (int, error) { return len(b), nil }
func (p *pipe) Close() error                { return nil }

func main() {
	if err := terminal.Load(); err != nil {
		panic(err)
	}
	lib, _ := terminal.LibraryPath()
	fmt.Println("library:", lib)

	p := &pipe{}
	term, err := terminal.New(terminal.Options{Conn: p, ResizeByConn: true})
	if err != nil {
		panic(err)
	}
	defer term.Close()
	term.Resize(80, 24)
	term.Feed([]byte("hello \u4e2d\u6587 \U0001F44B\r\nsecond line\r\n"))
	cols, rows := term.Size()
	fmt.Printf("size=%dx%d\n", cols, rows)
	fmt.Printf("TEXT: %q\n", term.Text())

	m, err := term.NewMirror()
	if err != nil {
		panic(err)
	}
	frame, due := m.Frame()
	fmt.Printf("mirror frame bytes=%d due=%v\n", len(frame), due)

	// a second terminal shown from frames
	win, err := terminal.New(terminal.Options{Conn: &pipe{}, ResizeByConn: true})
	if err != nil {
		panic(err)
	}
	defer win.Close()
	win.Feed(frame)
	fmt.Printf("mirror TEXT: %q\n", win.Text())
}
