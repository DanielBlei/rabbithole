// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"os/exec"
	"strings"
	"testing"
)

// TestFeedBulkJavaScript runs the browser script against a tiny local DOM, so
// the behavioral contract is reproducible rather than living in an ad-hoc
// harness. Node is part of the CI runners; a developer without it still gets
// the Go and markup coverage.
func TestFeedBulkJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	cmd := exec.Command(node, "--test", "testdata/bulk.test.mjs")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

func TestFeedSelectMode(t *testing.T) {
	w := newTestWeb(t)
	page := get(t, w, "/feed")

	wantAttrs(t, "select button", tagWith(t, page, "class", "nav-btn selbtn"), map[string]string{
		"type": "button", "data-bulk-toggle": present, "aria-pressed": "false",
	})
	wantAttrs(t, "dock", tagWith(t, page, "aria-label", "Bulk actions"), map[string]string{
		"role": "toolbar", "data-bulk-dock": present, "hidden": present,
	})
	wantAttrs(t, "pane", tagWith(t, page, "id", "pane"), map[string]string{"data-matching": "1"})
	wantAttrs(t, "dock status", tagWith(t, page, "class", "dock__msg"), map[string]string{
		"role": "status", "data-bulk-status": present,
	})
	for _, action := range []string{"bookmark", "seen", "hide", "unhide"} {
		wantAttrs(t, action, tagWith(t, page, "data-bulk-action", action), map[string]string{
			"type": "button", "disabled": present,
		})
	}
	wantAttrs(t, "confirm view", tagWith(t, page, "aria-label", "Confirm action"), map[string]string{
		"role": "group", "data-bulk-ask": present, "inert": present,
	})
	for _, hook := range []string{"data-bulk-cancel", "data-bulk-apply", "data-bulk-controls", "data-bulk-q-minimal",
		"data-bulk-beyond", "data-bulk-loses", ">cancel<", ">Cancel<", ">apply<", ">Apply<"} {
		if !strings.Contains(page, hook) {
			t.Errorf("feed page missing %s", hook)
		}
	}
	for _, hook := range []string{"data-bulk-page", "data-bulk-all", "data-bulk-done", `id="statTotal"`} {
		if !strings.Contains(page, hook) {
			t.Errorf("feed page missing %s", hook)
		}
	}
	// Both looks' wording is in the markup; the stylesheet shows one.
	for _, word := range []string{">select<", ">Select<", ">selecting<", ">Selecting<", ">done<", ">Done<"} {
		if !strings.Contains(page, word) {
			t.Errorf("feed page missing wording %q", word)
		}
	}
}

func TestFeedRowCarriesBulkTick(t *testing.T) {
	w := newTestWeb(t)
	page := get(t, w, "/feed")
	if n := strings.Count(page, `data-bulk-check`); n != 1 {
		t.Errorf("%d bulk ticks, want 1 (one seeded item)", n)
	}
	wantAttrs(t, "row tick", tagWith(t, page, "aria-label", "Select A"), map[string]string{
		"type": "checkbox", "class": "row__check", "data-bulk-check": present,
		"autocomplete": "off", "value": "a", "aria-describedby": "pick-desc-a",
	})
}
