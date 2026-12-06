// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"strings"
	"testing"
)

func TestFanoutTurnsAPanicIntoAnError(t *testing.T) {
	f := newFanout(context.Background())
	done := false
	f.do(func(context.Context) error { panic("boom") })
	f.do(func(context.Context) error { done = true; return nil })
	err := f.wait()
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("wait = %v, want an error naming the panic", err)
	}
	if !done {
		t.Fatal("the other read did not run to completion")
	}
}
