// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

var layoutPages = []string{"/feed", "/maze", "/sources", "/settings/general"}

// Preloads must match the @font-face url and CORS mode to be reused.
func TestDefaultFontsPreloaded(t *testing.T) {
	w := newTestWeb(t)
	want := []string{
		"ibm-plex-mono-v20-latin_latin-ext-regular.woff2",
		"ibm-plex-mono-v20-latin_latin-ext-500.woff2",
		"ibm-plex-mono-v20-latin_latin-ext-600.woff2",
		"archivo-v25-latin_latin-ext-700.woff2",
	}
	for _, path := range layoutPages {
		t.Run(path, func(t *testing.T) {
			_, body := getBody(t, w, path)
			for _, f := range want {
				href := "/static/fonts/" + f
				re := regexp.MustCompile(`<link[^>]*rel="preload"[^>]*href="` + regexp.QuoteMeta(href) + `"[^>]*>`)
				tag := re.FindString(body)
				if tag == "" {
					t.Errorf("no preload for %s", href)
					continue
				}
				for _, a := range []string{`as="font"`, `type="font/woff2"`, "crossorigin"} {
					if !strings.Contains(tag, a) {
						t.Errorf("%s preload lacks %s", f, a)
					}
				}
				css := readStatic(t, "static/style.css")
				if !strings.Contains(css, "url('"+href+"')") {
					t.Errorf("%s is not an @font-face url in style.css", href)
				}
			}
		})
	}
}

// tour.js is only loaded by tour-load.js; weather.js stays on every layout page.
func TestTourAndWeatherScriptTags(t *testing.T) {
	w := newTestWeb(t)
	for _, path := range layoutPages {
		t.Run(path, func(t *testing.T) {
			_, body := getBody(t, w, path)
			if strings.Contains(body, `src="/static/js/tour.js"`) {
				t.Error("tour.js is a static script tag")
			}
			for _, src := range []string{"/static/js/tour-load.js", "/static/js/weather.js"} {
				if !strings.Contains(body, `<script src="`+src+`" defer>`) {
					t.Errorf("missing %s", src)
				}
			}
		})
	}
}

func TestTourLoaderTriggers(t *testing.T) {
	js := readStatic(t, "static/js/tour-load.js")
	for _, want := range []string{"welcomeModal", "rh.tour", "[data-tour-start]", "/static/js/tour.js"} {
		if !strings.Contains(js, want) {
			t.Errorf("tour-load.js lacks %q", want)
		}
	}
	for _, path := range []string{"/settings/general"} {
		_, body := getBody(t, newTestWeb(t), path)
		if !strings.Contains(body, "data-tour-start") {
			t.Errorf("%s has no tour start control", path)
		}
	}
}

func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := staticFS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTourLoaderJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	out, err := exec.Command(node, "--test", "testdata/tour-load.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}
