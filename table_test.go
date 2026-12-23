package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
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
		if got := shortPath(c.path, c.home); got != c.want {
			t.Errorf("shortPath(%q, %q) = %q, want %q", c.path, c.home, got, c.want)
		}
	}
}

func TestSortAgents(t *testing.T) {
	s := []Session{
		{PID: 1, Host: "web", CWD: "/a"},
		{PID: 2, Host: "Box", CWD: "/z"},
		{PID: 3, Host: localName, SessionID: "a"}, // no known directory
		{PID: 5, Host: localName, CWD: "/b"},
		{PID: 4, Host: localName, CWD: "/b"},
		{PID: 6, Host: localName, CWD: "/b", SessionID: "a"},
		{PID: 7, Host: localName, CWD: "/a", SessionID: "z"},
	}
	sortAgents(s)
	var order strings.Builder
	for _, v := range s {
		order.WriteByte(byte('0' + v.PID))
	}
	if order.String() != "7645321" {
		t.Errorf("order = %s, want 7645321", order.String())
	}
}

func TestTablesNumberRows(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	var agents, saved bytes.Buffer
	if err := printTable(&agents, []Session{{SessionID: "a", CWD: "/home/me/shop"}, {SessionID: "b", CWD: "/home/bob/api"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := printSessions(&saved, []SavedSession{{SessionID: "a", CWD: "/home/me/shop"}, {SessionID: "b", CWD: "/home/bob/api"}}, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"agents": agents.String(), "sessions": saved.String()} {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "#  MACHINE") ||
			!strings.HasPrefix(lines[1], "1  ") || !strings.Contains(lines[1], " ~/shop") ||
			!strings.HasPrefix(lines[2], "2  ") || !strings.Contains(lines[2], " ~bob/api") {
			t.Errorf("%s:\n%s", name, out)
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
		if got := tablePath(path, "/home/me"); got != want {
			t.Errorf("tablePath(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestRawTables(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	const long = "/home/me/work/clients/shop-frontend"
	now := time.UnixMilli(100_000_000)
	var agents, saved bytes.Buffer
	if err := printTable(&agents, []Session{{ElapsedSecs: 7200, CWD: long}}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := printSessions(&saved, []SavedSession{{ModifiedAtMS: 10_000_000, SizeBytes: 5000, CWD: long}}, now, true); err != nil {
		t.Fatal(err)
	}
	for out, want := range map[string][]string{
		agents.String(): {"UPTIME (s)", " 7200 ", long},
		saved.String():  {"LAST ACTIVE (s ago)", "SIZE (bytes)", " 90000 ", " 5000\n", long},
	} {
		for _, part := range want {
			if !strings.Contains(out, part) {
				t.Errorf("no %q in:\n%s", part, out)
			}
		}
	}
}
