package readcache

import (
	"context"
	"sync"
)

// flights lets people asking for the same thing at the same moment wait for
// one making of it. The making stops only when nobody waits any more.
type flights struct {
	mu  sync.Mutex
	out map[string]*flight
}

type flight struct {
	done    chan struct{}
	waiting int
	stop    context.CancelFunc
	copy    *kept
	answer  any
	err     error
}

// do makes the thing under key with fn, or waits for the making in progress.
// joined says that another's making was used.
func (f *flights) do(ctx context.Context, key string, fn func(context.Context) (*kept, any, error)) (copied *kept, answer any, joined bool, err error) {
	f.mu.Lock()
	in, joined := f.out[key]
	if !joined {
		// The first to ask may leave: the making is for all who wait.
		making, stop := context.WithCancel(context.WithoutCancel(ctx))
		in = &flight{done: make(chan struct{}), stop: stop}
		if f.out == nil {
			f.out = map[string]*flight{}
		}
		f.out[key] = in
		go func() {
			defer stop()
			defer func() {
				f.mu.Lock()
				if f.out[key] == in {
					delete(f.out, key)
				}
				f.mu.Unlock()
				close(in.done)
			}()
			in.err = context.Canceled // what is answered if fn panics
			in.copy, in.answer, in.err = guarded(making, fn)
		}()
	}
	in.waiting++
	f.mu.Unlock()
	select {
	case <-in.done:
		return in.copy, in.answer, joined, in.err
	case <-ctx.Done():
		f.mu.Lock()
		if in.waiting--; in.waiting == 0 {
			in.stop()
			if f.out[key] == in {
				delete(f.out, key)
			}
		}
		f.mu.Unlock()
		return nil, nil, joined, ctx.Err()
	}
}
