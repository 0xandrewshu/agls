package main

import (
	"strings"
	"testing"
)

func TestVersionStatus(t *testing.T) {
	for _, c := range []struct{ latest, current, want string }{
		{"v0.2.0", "v0.1.0", "A new version is available"},
		{"v0.10.0", "v0.9.0", "A new version is available"}, // numbers, not text
		{"v0.1.0", "v0.1.0", "No new version"},
		{"v0.1.0", "v0.2.0", "No new version"},
		{"v0.1.0", "dev", "development build"},
	} {
		if got := versionStatus(c.latest, c.current); !strings.Contains(got, c.want) {
			t.Errorf("versionStatus(%s, %s) = %q, want %q", c.latest, c.current, got, c.want)
		}
	}
}

func TestTokenFor(t *testing.T) {
	for _, c := range []struct{ base, want string }{
		{"https://api.github.com", "secret"},
		{"http://127.0.0.1:8080", ""},
		{"https://api.github.com.evil.example", ""},
		{"https://api.github.com/", ""},
		{"", ""},
	} {
		if got := tokenFor(c.base, "secret"); got != c.want {
			t.Errorf("tokenFor(%q) = %q, want %q", c.base, got, c.want)
		}
	}
}
