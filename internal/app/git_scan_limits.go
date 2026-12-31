package app

import (
	"context"
	"errors"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"sync"
)

type backgroundGitKey struct{}

func backgroundGit(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundGitKey{}, true)
}
func isBackgroundGit(ctx context.Context) bool {
	v, _ := ctx.Value(backgroundGitKey{}).(bool)
	return v
}

type gitScanLimiter struct {
	mu    sync.Mutex
	slots map[string]chan struct{}
}

func (l *gitScanLimiter) acquire(ctx context.Context, host string) (func(), error) {
	l.mu.Lock()
	if l.slots == nil {
		l.slots = map[string]chan struct{}{}
	}
	slot := l.slots[host]
	if slot == nil {
		n := 1
		if host == "" {
			n = 2
		}
		slot = make(chan struct{}, n)
		l.slots[host] = slot
	}
	l.mu.Unlock()
	select {
	case slot <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-slot
			return nil, err
		}
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func hostScanUnavailable(err error) bool {
	var pe *protocol.Error
	return errors.As(err, &pe) && pe.Code == protocol.CodeHostUnavailable
}
