// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/DanielBlei/rabbithole/internal/store"
)

// itemsBulkLimit bounds the body of a bulk request. It holds the comma-joined
// id of every item a large store has, with room to spare.
const itemsBulkLimit = 16 << 20

// itemBulkOps maps the action names a bulk request may carry to store ops.
var itemBulkOps = map[string]store.ItemBulkOp{
	"bookmark": store.ItemBookmark,
	"seen":     store.ItemSeen,
	"hide":     store.ItemHide,
	"unhide":   store.ItemUnhide,
}

// matchingIDsReply is the body of GET /items/matching.
type matchingIDsReply struct {
	IDs []string `json:"ids"`
}

// bulkItemsReply is the body of POST /items/bulk.
type bulkItemsReply struct {
	Changed int `json:"changed"`
}

// handleItemsMatching lists the id of every item the feed query selects, with
// no page limit, so a bulk action can cover the whole filtered set. It takes
// the same parameters as /feed.
func (s *Web) handleItemsMatching(w http.ResponseWriter, r *http.Request) {
	fq := parseFeedQuery(r.URL.Query())
	ids := []string{}
	// Every status chip cleared matches nothing. Passing the empty set on
	// would read as all statuses instead.
	if len(fq.filter.Statuses) > 0 {
		got, err := s.db.MatchingIDs(r.Context(), fq.filter)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		ids = got
	}
	writeJSONReply(w, matchingIDsReply{IDs: ids})
}

// handleItemsBulk applies one action to the items named in the comma-joined
// ids field and answers with how many rows changed. Ids that match no item are
// ignored.
func (s *Web) handleItemsBulk(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, itemsBulkLimit)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "could not read the form", http.StatusBadRequest)
		}
		return
	}
	op, ok := itemBulkOps[r.PostFormValue("action")]
	if !ok {
		http.Error(w, "unknown bulk action", http.StatusBadRequest)
		return
	}
	ids := parseItemIDs(r.PostFormValue("ids"))
	if len(ids) == 0 {
		http.Error(w, "no items selected", http.StatusBadRequest)
		return
	}
	changed, err := s.db.SetUserStateMany(r.Context(), ids, op)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSONReply(w, bulkItemsReply{Changed: changed})
}

// parseItemIDs splits a comma-joined id list, dropping blanks and repeats.
func parseItemIDs(raw string) []string {
	seen := make(map[string]struct{})
	var ids []string
	for part := range strings.SplitSeq(raw, ",") {
		id := strings.TrimSpace(part)
		if _, dup := seen[id]; id == "" || dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// writeJSONReply answers 200 with v as a JSON body.
func writeJSONReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
