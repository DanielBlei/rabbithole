// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

// Package ci guards invariants of the repository's GitHub Actions workflows.
package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type releaseWorkflow struct {
	Permissions map[string]string     `yaml:"permissions"`
	Jobs        map[string]releaseJob `yaml:"jobs"`
}

type releaseJob struct {
	Needs any           `yaml:"needs"`
	Steps []releaseStep `yaml:"steps"`
}

type releaseStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

func repoFile(t *testing.T, parts ...string) string {
	t.Helper()
	return filepath.Join(append([]string{"..", ".."}, parts...)...)
}

func readReleaseWorkflow(t *testing.T) releaseWorkflow {
	t.Helper()
	raw, err := os.ReadFile(repoFile(t, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf releaseWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse release.yml: %v", err)
	}
	return wf
}

func needsSet(job releaseJob) map[string]bool {
	out := make(map[string]bool)
	switch v := job.Needs.(type) {
	case string:
		out[v] = true
	case []any:
		for _, item := range v {
			if name, ok := item.(string); ok {
				out[name] = true
			}
		}
	}
	return out
}

// A tag push must not publish until the tagged commit has a successful CI
// run. The release job is the only thing that talks to GoReleaser, so it has
// to depend on a gate that checks CI first.
func TestReleaseWorkflowGatesOnCI(t *testing.T) {
	wf := readReleaseWorkflow(t)

	release, ok := wf.Jobs["release"]
	if !ok {
		t.Fatal("release.yml has no release job")
	}
	if !needsSet(release)["gate"] {
		t.Fatal("release job does not depend on a gate job")
	}

	gate, ok := wf.Jobs["gate"]
	if !ok {
		t.Fatal("release.yml has no gate job")
	}

	var check *releaseStep
	for i := range gate.Steps {
		if strings.Contains(gate.Steps[i].Run, "actions/workflows/ci.yml/runs") {
			check = &gate.Steps[i]
			break
		}
	}
	if check == nil {
		t.Fatal("gate job does not query the CI workflow")
	}
	// The API's status= filter can miss a finished run, so the gate checks
	// the conclusion here instead.
	for _, want := range []string{"gh api", "head_sha=$SHA", "event=push", `conclusion == "success"`} {
		if !strings.Contains(check.Run, want) {
			t.Errorf("gate step does not contain %q", want)
		}
	}
	for key, want := range map[string]string{
		"GH_TOKEN": "${{ secrets.GITHUB_TOKEN }}",
		"REPO":     "${{ github.repository }}",
		"SHA":      "${{ github.sha }}",
	} {
		if got := check.Env[key]; got != want {
			t.Errorf("gate env %s = %q, want %q", key, got, want)
		}
	}

	if got := wf.Permissions["actions"]; got != "read" {
		t.Errorf("workflow actions permission = %q, want read", got)
	}
	if got := wf.Permissions["contents"]; got != "write" {
		t.Errorf("workflow contents permission = %q, want write", got)
	}
}

var (
	usesLine = regexp.MustCompile(`(?m)^\s*(?:-\s*)?uses:\s*(\S+)\s*(?:#\s*(\S+))?\s*$`)
	shaRef   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+@[0-9a-f]{40}$`)
)

// Every action the release path runs is pinned to a full commit SHA with the
// human-readable version beside it, so a tag cannot silently pick up a new
// toolchain.
func TestWorkflowActionsArePinnedToSHAs(t *testing.T) {
	paths, err := filepath.Glob(repoFile(t, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no workflow files found")
	}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range usesLine.FindAllStringSubmatch(string(raw), -1) {
			uses, comment := match[1], match[2]
			if !shaRef.MatchString(uses) {
				t.Errorf("%s: action %q is not pinned to a 40-character SHA", path, uses)
			}
			if comment == "" {
				t.Errorf("%s: action %q has no version comment", path, uses)
			}
		}
	}
}
