package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func TestParseIncus(t *testing.T) {
	data := []byte(`[
	 {"name":"claude-1","status":"Running","state":{"network":{
	   "docker0":{"addresses":[{"family":"inet","scope":"global","address":"172.17.0.1"}]},
	   "enp5s0":{"addresses":[{"family":"inet6","scope":"global","address":"fd::1"},{"family":"inet","scope":"global","address":"10.0.0.5"}]}}}},
	 {"name":"claude-2","status":"Stopped"},
	 {"name":"other-1","status":"Running"},
	 {"name":"claude-3","status":"Running","state":{"network":{}}}]`)
	got, warnings, err := parseIncus(data, incusSource{Host: "box", User: "agent", Match: []string{"claude*"}}, "/k")
	if err != nil || names(got) != "claude-1" || got[0].Dest != "10.0.0.5" || len(warnings) != 1 {
		t.Fatalf("incus = %+v, %v, %v", got, warnings, err)
	}
	for _, want := range []string{"ProxyJump=box", "User=agent", "HostKeyAlias=claude-1", `UserKnownHostsFile="/k"`} {
		if !slices.Contains(got[0].Opts, want) {
			t.Errorf("options %v lack %s", got[0].Opts, want)
		}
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
	file := filepath.Join(t.TempDir(), "config.json")
	if c, err := loadConfig(file); err != nil || !enabled(c.Herdr) {
		t.Errorf("missing file: %+v, %v", c, err)
	}
	writeFile(t, file, `{"herdr":false,"hosts":[{"name":"a"}]}`)
	if c, err := loadConfig(file); err != nil || enabled(c.Herdr) || len(c.Hosts) != 1 {
		t.Errorf("config: %+v, %v", c, err)
	}
	writeFile(t, file, `{"host":[]}`)
	if _, err := loadConfig(file); err == nil {
		t.Error("accepted a misspelled key")
	}
}
