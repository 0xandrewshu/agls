package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agls/internal/agent"
	"agls/internal/cli"
	"agls/internal/remote"
	"agls/internal/trace"
)

func TestTableColumns(t *testing.T) {
	s := agent.Session{AgentCLI: "claude", PID: 42, MemMB: 7}
	for full, want := range map[bool]string{
		false: "#=3 MACHINE=local AGENT=claude STATUS=- SESSION ID=- BRANCH=- CWD=-",
		true:  "#=3 MACHINE=local AGENT=claude PID=42 STATUS=- UPTIME=0s MEM=7M MODEL=- SESSION ID=- BRANCH=- CWD=-",
	} {
		header, row := tableHeader(full, false), tableRow(3, s, "/home/me", full, false)
		cells := make([]string, len(header))
		for i := range header {
			cells[i] = header[i] + "=" + row[i]
		}
		if got := strings.Join(cells, " "); got != want {
			t.Errorf("full=%v: %s; want %s", full, got, want)
		}
	}
}

func TestSortAgents(t *testing.T) {
	s := []agent.Session{
		{PID: 1, Host: "web", CWD: "/a"},
		{PID: 2, Host: "Box", CWD: "/z"},
		{PID: 3, Host: cli.LocalName, SessionID: "a"}, // no known directory
		{PID: 5, Host: cli.LocalName, CWD: "/b"},
		{PID: 4, Host: cli.LocalName, CWD: "/b"},
		{PID: 6, Host: cli.LocalName, CWD: "/b", SessionID: "a"},
		{PID: 7, Host: cli.LocalName, CWD: "/a", SessionID: "z"},
	}
	agent.SortAgents(s)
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
	if err := printTable(&agents, []agent.Session{{SessionID: "a", CWD: "/home/me/shop"}, {SessionID: "b", CWD: "/home/bob/api"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := trace.PrintSessions(&saved, []trace.SavedSession{{SessionID: "a", CWD: "/home/me/shop"}, {SessionID: "b", CWD: "/home/bob/api"}}, time.Now(), false); err != nil {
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

func TestRawTables(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	const long = "/home/me/work/clients/shop-frontend"
	now := time.UnixMilli(100_000_000)
	var agents, saved bytes.Buffer
	if err := printTable(&agents, []agent.Session{{ElapsedSecs: 7200, CWD: long}}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := trace.PrintSessions(&saved, []trace.SavedSession{{ModifiedAtMS: 10_000_000, SizeBytes: 5000, CWD: long}}, now, true); err != nil {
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

func TestFilter(t *testing.T) {
	sessions := []agent.Session{
		{PID: 1, Status: "busy", Model: "model-a", Host: "box"},
		{PID: 2, Status: "idle"},
	}
	for expr, want := range map[string][]int{
		"":                                      {1, 2},
		`.status == "busy"`:                     {1},
		`select(.status == "idle")`:             {2},
		`.host == "box" and .pid < 2`:           {1},
		`(.model // "") | startswith("model-")`: {1},
		`.model`:                                {1}, // absent is null
		`empty`:                                 {},
	} {
		f, err := cli.NewFilter(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		got, err := cli.ApplyFilter(f, sessions)
		if err != nil || len(got) != len(want) {
			t.Errorf("%s: got %+v, %v; want PIDs %v", expr, got, err, want)
			continue
		}
		for i := range got {
			if got[i].PID != want[i] {
				t.Errorf("%s: got PID %d, want %d", expr, got[i].PID, want[i])
			}
		}
	}
	for _, bad := range []string{`.status ==`, `nosuchfunction`} {
		if _, err := cli.NewFilter(bad); err == nil {
			t.Errorf("%s compiled", bad)
		}
	}
	f, err := cli.NewFilter(`.model | startswith("m")`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.ApplyFilter(f, sessions); err == nil {
		t.Error("an error on a missing field was swallowed")
	}
}

func TestCurrentDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, link := filepath.Join(root, "app"), filepath.Join(root, "link")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	sessions := []agent.Session{
		{PID: 1, CWD: dir},
		{PID: 2, CWD: filepath.Join(dir, "sub")},
		{PID: 3, CWD: dir + "2"},
		{PID: 4, CWD: root},
		{PID: 5},
	}
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(before) })
	for _, from := range []string{dir, link} {
		if err := os.Chdir(from); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PWD", from) // as a shell does, which keeps the symlink's name
		dirs, err := cli.CurrentDirs()
		if err != nil {
			t.Fatal(err)
		}
		got := cli.InDirs(dirs, sessions, func(s agent.Session) string { return s.CWD })
		if len(got) != 1 || got[0].PID != 1 {
			t.Errorf("from %s: got %+v, want only PID 1", from, got)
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
		cmd := exec.Command("sh", "-c", remote.RemoteCommand) //nolint:gosec // G204: a constant
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
			t.Errorf("%s: ran %q, %v; want %q", c.name, got, err, c.want)
		}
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
	err := trace.FetchTrace(context.Background(), remote.Target{Name: "box", Dest: "box"}, "abc-1", "", 50*time.Millisecond, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "took over 50ms") {
		t.Errorf("error %v", err)
	}
}

func TestRemoteSessionAndTraceCommands(t *testing.T) {
	plain, err := trace.RemoteTraceCommand("abc-1", "")
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := trace.RemoteTraceCommand("abc-1", trace.DefaultBase)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, command, help, want string
		exit                      int
	}{
		{"sessions", trace.SessionsCommand, usage, "sessions --json --all-hosts=false", 0},
		{"sessions that ask everyone", trace.SessionsCommand, "Usage: agls sessions [--json] [HOST...]", "sessions --json local", 0},
		{"trace", plain, usage, "trace --raw --all-hosts=false abc-1", 0},
		{"when it was traces", plain, "agls sessions [-r,--raw]\nagls traces [-a,--all-hosts] [-r,--raw]", "traces --raw --all-hosts=false abc-1", 0},
		{"traces before --raw", plain, "agls sessions [-a,--all-hosts] [-r,--raw]\nagls traces [-a,--all-hosts]\nagls live", "traces --all-hosts=false abc-1", 0},
		{"traces before --all-hosts", plain, "Usage: agls traces [SESSION-ID]", "traces abc-1", 0},
		{"filtered", filtered, usage, "trace -k full_agents --all-hosts=false abc-1", 0},
		{"filtered when it was traces", filtered, "agls traces [-a,--all-hosts] [-k,--jq-output-filter-key KEY]", "traces -k full_agents --all-hosts=false abc-1", 0},
		{"traces before filters", filtered, "agls traces [-a,--all-hosts]", "traces --all-hosts=false abc-1", 0},
		{"too old for sessions", trace.SessionsCommand, "Usage: agls [--json]", "too old for sessions", 1},
		{"too old for trace", plain, "Usage: agls [--json]", "too old for trace", 1},
		{"not installed", trace.SessionsCommand, "", "", 127},
	} {
		out, exit := fakeRemote(t, c.command, c.help)
		if exit != c.exit || !strings.Contains(out, c.want) {
			t.Errorf("%s: %q, exit %d; want %q, exit %d", c.name, out, exit, c.want, c.exit)
		}
	}
	for _, id := range []string{"", "a b", "x';id;'", "$(id)", "-o"} {
		if _, err := trace.RemoteTraceCommand(id, ""); err == nil {
			t.Errorf("accepted the ID %q", id)
		}
	}
}

// fakeRemote runs a remote command as another machine would, against an agls
// that prints the given help and otherwise echoes its arguments.
func fakeRemote(t *testing.T, command, help string) (string, int) {
	t.Helper()
	home := t.TempDir()
	if help != "" {
		fake := filepath.Join(home, ".local", "bin", "agls")
		writeFile(t, fake, "#!/bin/sh\nif [ \"$1\" = --help ]; then cat >&2 <<'END'\n"+help+"\nEND\nelse echo \"$*\"; fi\n")
		if err := os.Chmod(fake, 0o700); err != nil { //nolint:gosec // G302: the test runs it
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", "-c", command) //nolint:gosec // G204: the commands under test
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	cmd.WaitDelay = time.Second
	out, _ := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), cmd.ProcessState.ExitCode()
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
