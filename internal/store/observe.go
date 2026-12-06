// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

type observedDialect struct {
	dialect
	fn func(query string)
}

func (o observedDialect) rebind(q string) string {
	o.fn(q)
	return o.dialect.rebind(q)
}

// ObserveStatements calls fn with every statement sent from now on. Call it
// before the store is shared; fn may run on any goroutine.
func (s *Store) ObserveStatements(fn func(query string)) {
	s.d = observedDialect{dialect: s.d, fn: fn}
}
