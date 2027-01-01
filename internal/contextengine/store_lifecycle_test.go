package contextengine

import (
	"sync"
	"testing"
)

func TestStoreConcurrentAvailabilityAndClose(t *testing.T) {
	for i := 0; i < 3; i++ {
		s := openStore(t.TempDir(), 0)
		if !s.available() {
			t.Fatal("fixture unavailable")
		}
		start := make(chan struct{})
		ready := make(chan struct{})
		done := make(chan struct{})
		var readers sync.WaitGroup
		readers.Add(1)
		go func() {
			defer readers.Done()
			<-start
			close(ready)
			for {
				select {
				case <-done:
					return
				default:
					_ = s.available()
				}
			}
		}()
		close(start)
		<-ready
		if err := s.close(); err != nil {
			t.Fatal(err)
		}
		close(done)
		readers.Wait()
		if s.available() {
			t.Fatal("closed store reported available")
		}
	}
}
