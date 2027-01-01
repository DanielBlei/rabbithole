// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/store"
)

func TestWaitForStore(t *testing.T) {
	held := fmt.Errorf("%w: test", store.ErrStoreInUse)
	broken := errors.New("connection refused")
	ready := &store.Store{}
	tests := []struct {
		name      string
		wait      time.Duration
		results   []error // one per attempt; the last repeats, nil opens
		wantErr   error
		wantCalls int // 0 means more than one
	}{
		{"opens at once", time.Minute, []error{nil}, nil, 1},
		{"opens once released", time.Minute, []error{held, held, nil}, nil, 3},
		{"no wait fails at once", 0, []error{held}, store.ErrStoreInUse, 1},
		{"gives up at the deadline", 20 * time.Millisecond, []error{held}, store.ErrStoreInUse, 0},
		{"other errors do not retry", time.Minute, []error{broken}, broken, 1},
		{"other errors end a wait", time.Minute, []error{held, broken}, broken, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			db, err := waitForStore(t.Context(), tt.wait, time.Millisecond, func() (*store.Store, error) {
				res := tt.results[min(calls, len(tt.results)-1)]
				calls++
				if res != nil {
					return nil, res
				}
				return ready, nil
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if (db == ready) != (tt.wantErr == nil) {
				t.Errorf("store returned = %v with err %v", db == ready, err)
			}
			if tt.wantCalls != 0 && calls != tt.wantCalls || tt.wantCalls == 0 && calls < 2 {
				t.Errorf("open called %d times, want %d", calls, tt.wantCalls)
			}
		})
	}
}

func TestWaitForStoreEndsAtTheDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	_, err := waitForStore(ctx, 20*time.Millisecond, time.Hour, func() (*store.Store, error) {
		return nil, store.ErrStoreInUse
	})
	if !errors.Is(err, store.ErrStoreInUse) {
		t.Fatalf("err = %v, want ErrStoreInUse", err)
	}
}

func TestWaitForStoreStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	_, err := waitForStore(ctx, time.Hour, time.Hour, func() (*store.Store, error) {
		cancel()
		return nil, store.ErrStoreInUse
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestFrontHandlerWaitsForTheApp(t *testing.T) {
	front := &frontHandler{}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		front.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	if got := get("/healthz").Code; got != http.StatusOK {
		t.Errorf("/healthz while starting = %d, want 200", got)
	}
	head := httptest.NewRecorder()
	front.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/healthz", nil))
	if head.Code != http.StatusOK {
		t.Errorf("HEAD /healthz while starting = %d, want 200", head.Code)
	}
	for _, path := range []string{"/", "/login", "/readyz", "/api/items"} {
		rec := get(path)
		if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s while starting = %d, Retry-After %q; want 503 with one",
				path, rec.Code, rec.Header().Get("Retry-After"))
		}
	}
	front.set(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	if got := get("/").Code; got != http.StatusTeapot {
		t.Errorf("/ once set = %d, want the app's answer", got)
	}
}
