// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"fmt"
	"sync"
)

// fanout runs independent reads side by side. The first error cancels ctx and
// is what wait returns; a read that only degrades the page returns nil. Each
// read writes its own variables, which are safe to read after wait.
type fanout struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	mu     sync.Mutex
	err    error
}

func newFanout(parent context.Context) *fanout {
	ctx, cancel := context.WithCancel(parent)
	return &fanout{ctx: ctx, cancel: cancel}
}

func (f *fanout) do(fn func(ctx context.Context) error) {
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		// The server recovers panics only on the request's own goroutine.
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("read panicked: %v", r)
				}
			}()
			return fn(f.ctx)
		}()
		if err != nil {
			f.mu.Lock()
			if f.err == nil {
				f.err = err
				f.cancel()
			}
			f.mu.Unlock()
		}
	}()
}

func (f *fanout) wait() error {
	f.wg.Wait()
	f.cancel()
	return f.err
}
