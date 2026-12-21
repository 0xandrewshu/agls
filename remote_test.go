package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func names(targets []target) string {
	out := make([]string, len(targets))
	for i, t := range targets {
		out[i] = t.Name
	}
	return strings.Join(out, " ")
}

func TestParseToolHosts(t *testing.T) {
	got, err := parseHerdr([]byte(`[{"label":"a","target":"u@a","enabled":true},{"label":"b","target":"b","enabled":false}]`))
	if err != nil || names(got) != "a" || got[0].Dest != "u@a" {
		t.Errorf("herdr = %+v, %v", got, err)
	}
	got, skipped, err := parseRex([]byte(`{"hosts":[
		{"label":"a","endpoints":["a.example","ssh://u@a:22"]},
		{"label":"b","endpoint":"ssh://b"},
		{"label":"c","endpoints":["c.example"]}]}`))
	if err != nil || names(got) != "a b" || got[0].Dest != "ssh://u@a:22" || !slices.Equal(skipped, []string{"c"}) {
		t.Errorf("rex = %+v, %v, %v", got, skipped, err)
	}
}

func TestSelectAndDedupe(t *testing.T) {
	all := dedupe([]target{
		{Name: "a", Source: "config", Dest: "a"},
		{Name: "a", Source: "herdr", Dest: "u@a"},
		{Name: "alias", Source: "herdr", Dest: "a"},
		{Name: "b", Source: "herdr", Dest: "b"},
	})
	if names(all) != "a b" || all[0].Source != "config" {
		t.Errorf("dedupe = %+v", all)
	}
	got := selectTargets(all, []string{"b", "new", "b"})
	if names(got) != "b new" || got[1].Dest != "new" {
		t.Errorf("select = %+v", got)
	}
}

func TestSSHArgsAndUnsafeDestinations(t *testing.T) {
	args := sshArgs(target{Dest: "host", Opts: []string{"-i", "k"}}, "cmd", 100*time.Millisecond)
	if !slices.Equal(args[len(args)-3:], []string{"--", "host", "cmd"}) || !slices.Contains(args, "ConnectTimeout=1") {
		t.Errorf("args = %v", args)
	}
	for _, want := range []string{"ForwardAgent=no", "ForwardX11=no", "ClearAllForwardings=yes"} {
		if !slices.Contains(args, want) {
			t.Errorf("args %v lack %s", args, want)
		}
	}
	for _, dest := range []string{"", "-oProxyCommand=x", "a b", "a,b"} {
		if safeDest(dest) {
			t.Errorf("safeDest(%q) = true", dest)
		}
	}
}

func TestQueryHosts(t *testing.T) {
	ssh := func(t target, _ string) ([]byte, error) {
		switch t.Dest {
		case "good":
			return []byte(`{"sessions":[{"agent_cli":"claude","pid":5}]}`), nil
		case "bare":
			return nil, errNotFound
		case "noisy":
			return []byte("Welcome!\n{}"), nil
		}
		return nil, errors.New("connection refused")
	}
	var targets []target
	for _, n := range []string{"good", "bare", "noisy", "down"} {
		targets = append(targets, target{Name: n, Dest: n})
	}
	statuses, sessions := queryHosts(targets, ssh, runningAgents)
	if len(sessions) != 1 || sessions[0].Host != "good" || !statuses[0].OK {
		t.Errorf("statuses %+v, sessions %+v", statuses, sessions)
	}
	for i, want := range []string{"isn't installed", "unreadable reply", "connection refused"} {
		if s := statuses[i+1]; s.OK || !strings.Contains(s.Error, want) {
			t.Errorf("%s: %+v, want error containing %q", s.Name, s, want)
		}
	}
}

// The remote command must pick the local listing each release understands.
func TestRemoteCommand(t *testing.T) {
	if !strings.Contains(usage, "--all-hosts") {
		t.Fatal("usage lacks the text remoteCommand looks for")
	}
	for _, c := range []struct{ name, help, want string }{
		{"current", usage, "agents --json"},
		{"when it was ls", "Usage: agls ls [-j,--json] [HOST...]", "ls --json local"},
		{"before ls", "Usage: agls [--json | --version]", "--json"},
	} {
		home := t.TempDir()
		fake := filepath.Join(home, ".local", "bin", "agls")
		writeFile(t, fake, "#!/bin/sh\nif [ \"$1\" = --help ]; then cat >&2 <<'END'\n"+c.help+"\nEND\nelse echo \"$*\"; fi\n")
		if err := os.Chmod(fake, 0o700); err != nil { //nolint:gosec // G302: the test runs it
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", remoteCommand) //nolint:gosec // G204: a constant
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
			t.Errorf("%s: ran %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	if c, err := loadConfig(dir); err != nil || !enabled(c.Discovery.Herdr) || c.Network != (network{ReuseSeconds: defaultReuseSeconds}) {
		t.Errorf("missing file: %+v, %v", c, err)
	}
	old := filepath.Join(dir, "config.json")
	writeFile(t, old, `{"herdr":false}`)
	if _, err := loadConfig(dir); err == nil || !strings.Contains(err.Error(), "no longer read") {
		t.Errorf("only config.json: error %v", err)
	}
	file := filepath.Join(dir, "config.toml")
	writeFile(t, file, `
[network]
reuse_connections = true
[[hosts]]
name = "a"
[[hosts]]
name = "b"
ssh = "me@b.example"
[discovery]
herdr = false
`)
	c, err := loadConfig(dir)
	if err != nil || enabled(c.Discovery.Herdr) || !enabled(c.Discovery.Rex) || !c.Network.ReuseConnections || len(c.Hosts) != 2 || c.Hosts[1].SSH != "me@b.example" {
		t.Errorf("config: %+v, %v", c, err)
	}
	for _, bad := range []string{
		"herdr = false",                                                     // not under discovery
		"reuse_connections = true", "[[network]]\nreuse_connections = true", // not under network, or a list
		"[[host]]\nname = \"a\"",                                    // misspelled
		"[[hosts]]\nname = \"a\"\nreuse_connections = true",         // in the wrong section
		"[discovery]\nherdr = \"no\"", "{\"herdr\": false}", "x = ", // wrong type, JSON, broken
	} {
		writeFile(t, file, bad)
		if c, err := loadConfig(dir); err == nil || c.Discovery.Herdr != nil || c.Hosts != nil {
			t.Errorf("accepted %q: %+v, %v", bad, c, err)
		}
	}
}

// The example config must load as it is, with the defaults, and with every
// example in it uncommented, when it must set every setting there is.
func TestExampleConfig(t *testing.T) {
	data, err := os.ReadFile("docs/config.toml.example")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	load := func(text string) config {
		t.Helper()
		writeFile(t, filepath.Join(dir, "config.toml"), text)
		c, err := loadConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load(string(data))
	if !enabled(c.Discovery.Herdr) || !enabled(c.Discovery.Rex) || c.Network != (network{ReuseSeconds: defaultReuseSeconds}) ||
		len(c.Hosts) != 0 {
		t.Errorf("as it is, the example changes a default: %+v", c)
	}

	c = load(regexp.MustCompile(`(?m)^#(\S)`).ReplaceAllString(string(data), "$1"))
	if len(c.Hosts) != 2 {
		t.Fatalf("uncommented: %+v", c)
	}
	for _, section := range []any{c.Discovery, c.Hosts[1]} {
		for i, v := 0, reflect.ValueOf(section); i < v.NumField(); i++ {
			if v.Field(i).IsZero() {
				t.Errorf("the example doesn't show %T's %s", section, v.Type().Field(i).Name)
			}
		}
	}
	for i, n := 0, reflect.TypeOf(c.Network); i < n.NumField(); i++ {
		if key := n.Field(i).Tag.Get("toml"); !strings.Contains(string(data), "\n"+key+" = ") {
			t.Errorf("the example doesn't show %s", key)
		}
	}
}
