package cli

import (
	"strings"
	"testing"
)

func TestShortPath(t *testing.T) {
	for _, c := range []struct{ path, home, want string }{
		{"/home/me", "/home/me", "~"},
		{"/home/me/shop", "/home/me", "~/shop"},
		{"/home/me/shop", "/home/me/", "~/shop"},
		{"/home/meg/shop", "/home/me", "~meg/shop"},
		{"/home/bob", "/home/me", "~bob"},
		{"/Users/me/shop", "/home/me", "~/shop"}, // the same user on another machine
		{"/Users/bob/shop", "/home/me", "~bob/shop"},
		{"/Users/Shared/shop", "/home/me", "/Users/Shared/shop"},
		{"/data/me/shop", "/data/me", "~/shop"},
		{"/root/shop", "/root", "~/shop"},
		{"/root/shop", "/home/me", "~root/shop"},
		{"/rootfs", "/home/me", "/rootfs"},
		{"/srv/home/me", "/home/me", "/srv/home/me"},
		{"/home", "/home/me", "/home"},
		{"/home/", "/home/me", "/home/"},
		{"/srv/shop", "/", "/srv/shop"},
		{"/home/me/shop", "", "~me/shop"},
		{"", "/home/me", ""},
	} {
		if got := ShortPath(c.path, c.home); got != c.want {
			t.Errorf("shortPath(%q, %q) = %q, want %q", c.path, c.home, got, c.want)
		}
	}
}

func TestTablePath(t *testing.T) {
	for path, want := range map[string]string{
		"":                                      "",
		"/":                                     "/",
		"/home/me":                              "~",
		"/home/me/shop":                         "~/shop",
		"/home/me/work/clients/shop":            "~/w/c/shop",
		"/home/bob/work/shop":                   "~bob/w/shop",
		"/home/me/.config/shop":                 "~/.c/shop",
		"/srv/\u00e9t\u00e9/shop":               "/s/\u00e9/shop",
		"/home/me/w/" + strings.Repeat("a", 31): "~/w/" + strings.Repeat("a", 31), // 35 characters
		"/home/me/work/shop-frontend-with-a-very-long-name": "~/w/shop-fronten...a-very-long-name",
	} {
		if got := TablePath(path, "/home/me"); got != want {
			t.Errorf("tablePath(%q) = %q, want %q", path, got, want)
		}
	}
}
