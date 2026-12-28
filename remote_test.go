package main

import (
	"context"
	"errors"
	"flag"
	"io"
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
		{"current", usage, "agents --json --all-hosts=false"},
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
	if c, err := loadConfig(dir); err != nil || !enabled(c.Discovery.Herdr) {
		t.Errorf("missing file: %+v, %v", c, err)
	}
	old := filepath.Join(dir, "config.json")
	writeFile(t, old, `{"herdr":false}`)
	if _, err := loadConfig(dir); err == nil || !strings.Contains(err.Error(), "no longer read") {
		t.Errorf("only config.json: error %v", err)
	}
	file := filepath.Join(dir, "config.toml")
	writeFile(t, file, `
always_all_hosts = true
[network]
reuse_connections = true
reuse_connections_duration_seconds = 60
[[hosts]]
name = "a"
[[hosts]]
name = "b"
ssh = "me@b.example"
[discovery]
herdr = false
`)
	c, err := loadConfig(dir)
	if err != nil || !c.AlwaysAllHosts || enabled(c.Discovery.Herdr) || !enabled(c.Discovery.Rex) || len(c.removed) != 2 || len(c.Hosts) != 2 || c.Hosts[1].SSH != "me@b.example" {
		t.Errorf("config: %+v, %v", c, err)
	}
	for _, bad := range []string{
		"herdr = false",                                     // not under discovery
		"reuse_connections = true",                          // gone, and was never at the top
		"[[host]]\nname = \"a\"",                            // misspelled
		"[[hosts]]\nname = \"a\"\nreuse_connections = true", // in the wrong section
		"[network]\nalways_all_hosts = true",
		"[discovery]\nherdr = \"no\"", "{\"herdr\": false}", "x = ", // wrong type, JSON, broken
	} {
		writeFile(t, file, bad)
		if c, err := loadConfig(dir); err == nil || c.Discovery.Herdr != nil || c.Hosts != nil {
			t.Errorf("accepted %q: %+v, %v", bad, c, err)
		}
	}
}

// always_all_hosts is only the default: a flag wins, either way.
func TestAlwaysAllHosts(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "") // the tests may themselves run over SSH
	for _, c := range []struct {
		name, config string
		args         []string
		want, warns  bool
	}{
		{"no config", "", nil, false, false},
		{"on", "always_all_hosts = true", nil, true, false},
		{"off", "always_all_hosts = false", nil, false, false},
		{"off, with -a", "always_all_hosts = false", []string{"-a"}, true, false},
		{"on, with -a=false", "always_all_hosts = true", []string{"-a=false"}, false, false},
		{"on, asked by another agls", "always_all_hosts = true", []string{"--all-hosts=false"}, false, false},
		{"broken", "always_all_hosts = true\nx = ", nil, false, true},
	} {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		if c.config != "" {
			writeFile(t, filepath.Join(dir, "agls", "config.toml"), c.config)
		}
		flags := flag.NewFlagSet("test", flag.ContinueOnError)
		allHosts := allHostsFlag(flags)
		if err := flags.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		var stderr strings.Builder
		applyAlwaysAllHosts(flags, allHosts, &stderr)
		if *allHosts != c.want || (stderr.Len() > 0) != c.warns {
			t.Errorf("%s: %v, stderr %q; want %v, warning %v", c.name, *allHosts, stderr.String(), c.want, c.warns)
		}
	}
}

// An agls from before --all-hosts=false can't say that it wants one machine only.
func TestAskedByOlderAgls(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	writeFile(t, filepath.Join(dir, "agls", "config.toml"), "always_all_hosts = true")
	const conn = "192.0.2.1 50000 192.0.2.2 22"
	for _, c := range []struct {
		command, args, conn, tty string
		older                    bool
	}{
		{"agents", "--json", conn, "", true},
		{"sessions", "--json", conn, "", true},
		{"traces", "abc-1", conn, "", true},
		{"agents", "--json", "", "", false},             // not over SSH
		{"agents", "--json", conn, "/dev/pts/3", false}, // a person logged in
		{"agents", "", conn, "", false},
		{"agents", "-j", conn, "", false},
		{"sessions", "--json --current", conn, "", false},
		{"traces", "-k user abc-1", conn, "", false},
		{"live", "", conn, "", false}, // no agls asks another for this
	} {
		t.Setenv("SSH_CONNECTION", c.conn)
		t.Setenv("SSH_TTY", c.tty)
		flags := flag.NewFlagSet("agls "+c.command, flag.ContinueOnError)
		allHosts := allHostsFlag(flags)
		boolFlag(flags, "json", "j", "")
		boolFlag(flags, "current", "c", "")
		flags.String("k", "", "")
		if _, err := parseInterleaved(flags, strings.Fields(c.args)); err != nil {
			t.Fatal(err)
		}
		var stderr strings.Builder
		applyAlwaysAllHosts(flags, allHosts, &stderr)
		if *allHosts == c.older || (stderr.Len() > 0) != c.older {
			t.Errorf("%+v: all hosts %v, stderr %q", c, *allHosts, stderr.String())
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
	if !enabled(c.Discovery.Herdr) || !enabled(c.Discovery.Rex) ||
		len(c.Hosts) != 0 || c.AlwaysAllHosts || c.Summary.EnableAI {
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
	if !strings.Contains(string(data), "\nalways_all_hosts = ") {
		t.Error("the example doesn't show always_all_hosts")
	}
	if !strings.Contains(string(data), "\n[summary]\n") || !strings.Contains(string(data), "\nenable_ai = ") {
		t.Error("the example doesn't show enable_ai")
	}
}

// A setting that agls no longer has mustn't cost the user their machines.
func TestRemovedSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	writeFile(t, filepath.Join(dir, "agls", "config.toml"),
		"[network]\nreuse_connections = true\n[discovery]\nherdr = false\nrex = false\n[[hosts]]\nname = \"box\"\n")
	targets, _, warnings, err := remoteTargets()
	if err != nil || len(targets) != 1 || len(targets[0].Opts) != 0 {
		t.Errorf("targets %+v, %v", targets, err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "network.reuse_connections") {
		t.Errorf("warnings %q", warnings)
	}
}

func TestRemovedSettingsIgnoreCase(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.toml"), "[NETWORK]\nReuse_Connections = true\n[[hosts]]\nname = \"box\"\n")
	if c, err := loadConfig(dir); err != nil || len(c.Hosts) != 1 || !slices.Equal(c.removed, []string{"NETWORK.Reuse_Connections"}) {
		t.Errorf("config %+v, %v", c, err)
	}
}

// fetchTrace gives up on a machine that never finishes, if it has a limit.
func TestFetchTraceLimit(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "ssh"), "#!/bin/sh\nexec sleep 20\n")
	if err := os.Chmod(filepath.Join(dir, "ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	err := fetchTrace(context.Background(), target{Name: "box", Dest: "box"}, "abc-1", "", 50*time.Millisecond, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "took over 50ms") {
		t.Errorf("error %v", err)
	}
}

func TestGatherOneHost(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	writeFile(t, filepath.Join(dir, "agls", "config.toml"),
		"always_all_hosts = true\n[discovery]\nherdr = false\nrex = false\n[[hosts]]\nname = \"box\"\nssh = \"me@box.example\"\n[[hosts]]\nname = \"web\"\n")
	for host, want := range map[string]string{
		"box":     "me@box.example", // from the config
		"other":   "other",          // an SSH destination
		localName: "",
	} {
		var asked []string
		ssh := func(t target, _ string) ([]byte, error) {
			asked = append(asked, t.Dest)
			return []byte(`{"sessions": [{"pid": 1}]}`), nil
		}
		from := runningAgents
		local := false
		from.local = func() ([]Session, []string, error) { local = true; return nil, nil, nil }
		statuses, sessions, answered, targets := gather(false, host, ssh, io.Discard, from)
		if strings.Join(asked, " ") != want || local != (host == localName) || answered != 1 || len(statuses) != 1 || statuses[0].Name != host {
			t.Errorf("%s: asked %q, local %v, statuses %+v", host, asked, local, statuses)
		}
		if want != "" && (len(targets) != 1 || targets[0].Dest != want) {
			t.Errorf("%s: targets %+v", host, targets)
		}
		if want != "" && (len(sessions) != 1 || sessions[0].Host != host) {
			t.Errorf("%s: sessions %+v", host, sessions)
		}
	}

	for _, c := range []struct {
		args      []string
		all, fail bool
	}{
		{nil, true, false}, // always_all_hosts
		{[]string{"-H", "box"}, false, false},
		{[]string{"-H", localName}, false, false},
		{[]string{"-H", "box", "-a=false"}, false, false},
		{[]string{"-H", "box", "-a"}, true, true},
		{[]string{"-c"}, false, false}, // stays here, whatever the config says
		{[]string{"--current"}, false, false},
		{[]string{"-c", "-a"}, true, true},
		{[]string{"-c", "-H", "box"}, false, true},
		{[]string{"-c", "-a=false"}, false, false},
		{[]string{"-c=false"}, true, false},
	} {
		t.Setenv("SSH_CONNECTION", "")
		flags := flag.NewFlagSet("agls agents", flag.ContinueOnError)
		allHosts := allHostsFlag(flags)
		hostFlag(flags)
		currentFlag(flags)
		if err := flags.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		if err := chooseHosts(flags, allHosts, io.Discard); *allHosts != c.all || (err != nil) != c.fail {
			t.Errorf("%v: all %v, %v", c.args, *allHosts, err)
		}
	}
}

// A source that can't be read may have the name for another machine.
func TestNamedTargetWarnings(t *testing.T) {
	failed := []hostStatus{{Name: "herdr", Error: "listing machines: timed out"}}
	unknown := selectTargets(nil, []string{"box"})[0]
	if got := namedTargetWarnings(unknown, failed, nil); len(got) != 1 || !strings.Contains(got[0], "using box as an SSH destination") {
		t.Errorf("unknown name: %q", got)
	}
	if got := namedTargetWarnings(target{Name: "box", Source: "config"}, failed, nil); got != nil {
		t.Errorf("known name: %q", got)
	}
}
