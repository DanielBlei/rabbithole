// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"net/http"

	"github.com/rs/zerolog/log"
)

// handleNotePanel is fetched by a row without a note when its tab first opens.
func (s *Web) handleNotePanel(w http.ResponseWriter, r *http.Request) {
	row, err := s.db.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		httpStoreError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := feedTmpl.ExecuteTemplate(w, "note_panel", toRow(row)); err != nil {
		log.Error().Err(err).Msg("render note panel")
	}
}
