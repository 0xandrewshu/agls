package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSavedSessions(t *testing.T) {
	claude, codex := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(claude, "projects", "-work-my-app", "abc-1.jsonl"),
		`{"type":"mode"}
{"type":"user","cwd":"/work/my.app"}
`)
	writeFile(t, filepath.Join(claude, "projects", "-work-my-app", "abc-1", "subagents", "agent-x.jsonl"), "{}\n")
	writeFile(t, filepath.Join(claude, "projects", "-empty", "abc-2.jsonl"), "")
	day := filepath.Join(codex, "sessions", "2026", "01", "02")
	writeFile(t, filepath.Join(day, "rollout-2026-01-02T03-04-05-c1.jsonl"),
		`{"type":"session_meta","payload":{"id":"c1","cwd":"/work/p","source":"cli"}}`+"\n")
	writeFile(t, filepath.Join(day, "rollout-2026-01-02T03-04-06-c2.jsonl"),
		`{"type":"session_meta","payload":{"id":"c2","cwd":"/work/p","source":{"subagent":"x"}}}`+"\n")

	sessions, warnings := savedSessions(claude, codex)
	got := map[string]string{}
	for _, s := range sessions {
		got[s.SessionID] = s.AgentCLI + " " + s.CWD + " " + s.ProjectName
	}
	want := map[string]string{"abc-1": "claude /work/my.app my.app", "abc-2": "claude  ", "c1": "codex /work/p p"}
	if len(warnings) != 0 || len(got) != len(want) {
		t.Fatalf("sessions = %v, warnings %v; want %v", got, warnings, want)
	}
	for id, v := range want {
		if got[id] != v {
			t.Errorf("%s = %q, want %q", id, got[id], v)
		}
	}
}

func TestMarkLive(t *testing.T) {
	sessions := []SavedSession{
		{AgentCLI: "claude", SessionID: "open"},
		{AgentCLI: "claude", SessionID: "ended"},
		{AgentCLI: "codex", SessionID: "open"},
	}
	markLive(sessions, []Session{{AgentCLI: "claude", SessionID: "open"}, {AgentCLI: "codex"}}, true)
	for i, want := range []bool{true, false, false} {
		if live := sessions[i].Live; live == nil || *live != want {
			t.Errorf("session %d: live = %v, want %v", i, live, want)
		}
	}
}

// With a Codex agent's session unknown, only its other sessions' state is known.
func TestMarkLiveCodexUnknown(t *testing.T) {
	sessions := []SavedSession{
		{AgentCLI: "claude", SessionID: "ended"},
		{AgentCLI: "codex", SessionID: "open"},
		{AgentCLI: "codex", SessionID: "maybe"},
	}
	markLive(sessions, []Session{{AgentCLI: "codex", SessionID: "open"}, {AgentCLI: "codex"}}, false)
	if live := sessions[0].Live; live == nil || *live {
		t.Errorf("claude: live = %v, want false", live)
	}
	if live := sessions[1].Live; live == nil || !*live {
		t.Errorf("matched codex: live = %v, want true", live)
	}
	if live := sessions[2].Live; live != nil {
		t.Errorf("unmatched codex: live = %v, want unknown", *live)
	}
}

// If a machine can't say which sessions are live, they are still good, and its
// reason is passed on.
func TestLiveErrorPassedOn(t *testing.T) {
	ssh := func(target, string) ([]byte, error) {
		return []byte(`{"hosts": [{"name": "local", "ok": true, "live_error": "no ps"}], "sessions": [{"session_id": "a"}]}`), nil
	}
	from := source[SavedSession]{setHost: func(s *SavedSession, host string) { s.Host = host }}
	statuses, sessions := queryHosts([]target{{Name: "box"}}, ssh, from)
	if !statuses[0].OK || statuses[0].LiveError != "no ps" || len(sessions) != 1 {
		t.Errorf("got %+v, %+v", statuses, sessions)
	}
}

func TestSortSessions(t *testing.T) {
	s := []SavedSession{
		{SessionID: "1", Host: "web", CWD: "/a", ModifiedAtMS: 9},
		{SessionID: "2", Host: "box", CWD: "/z"},
		{SessionID: "3", Host: localName, ModifiedAtMS: 5}, // no known project
		{SessionID: "4", Host: localName, CWD: "/b", ModifiedAtMS: 4},
		{SessionID: "5", Host: localName, CWD: "/a", ModifiedAtMS: 1},
		{SessionID: "6", Host: localName, CWD: "/a", ModifiedAtMS: 3},
		{SessionID: "7", Host: localName, CWD: "/a", ModifiedAtMS: 3},
	}
	for by, want := range map[string]string{
		sortByProject: "6754321", sortByLastActive: "3467521", sortByID: "3456721",
	} {
		sortSessions(s, by)
		var order string
		for _, v := range s {
			order += v.SessionID
		}
		if order != want {
			t.Errorf("by %s: order = %s, want %s", by, order, want)
		}
	}
}

func TestSessionsRejectsUnknownSort(t *testing.T) {
	err := listSessions([]string{"-s", "size"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--sort must be") {
		t.Errorf("err = %v", err)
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

func TestRemoteSessionAndTraceCommands(t *testing.T) {
	trace, err := remoteTraceCommand("abc-1", "")
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := remoteTraceCommand("abc-1", defaultBase)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, command, help, want string
		exit                      int
	}{
		{"sessions", sessionsCommand, usage, "sessions --json --all-hosts=false", 0},
		{"sessions that ask everyone", sessionsCommand, "Usage: agls sessions [--json] [HOST...]", "sessions --json local", 0},
		{"trace", trace, usage, "trace --raw --all-hosts=false abc-1", 0},
		{"when it was traces", trace, "agls sessions [-r,--raw]\nagls traces [-a,--all-hosts] [-r,--raw]", "traces --raw --all-hosts=false abc-1", 0},
		{"traces before --raw", trace, "agls sessions [-a,--all-hosts] [-r,--raw]\nagls traces [-a,--all-hosts]\nagls live", "traces --all-hosts=false abc-1", 0},
		{"traces before --all-hosts", trace, "Usage: agls traces [SESSION-ID]", "traces abc-1", 0},
		{"filtered", filtered, usage, "trace -k full_agents --all-hosts=false abc-1", 0},
		{"filtered when it was traces", filtered, "agls traces [-a,--all-hosts] [-k,--jq-output-filter-key KEY]", "traces -k full_agents --all-hosts=false abc-1", 0},
		{"traces before filters", filtered, "agls traces [-a,--all-hosts]", "traces --all-hosts=false abc-1", 0},
		{"too old for sessions", sessionsCommand, "Usage: agls [--json]", "too old for sessions", 1},
		{"too old for trace", trace, "Usage: agls [--json]", "too old for trace", 1},
		{"not installed", sessionsCommand, "", "", 127},
	} {
		out, exit := fakeRemote(t, c.command, c.help)
		if exit != c.exit || !strings.Contains(out, c.want) {
			t.Errorf("%s: %q, exit %d; want %q, exit %d", c.name, out, exit, c.want, c.exit)
		}
	}
	for _, id := range []string{"", "a b", "x';id;'", "$(id)", "-o"} {
		if _, err := remoteTraceCommand(id, ""); err == nil {
			t.Errorf("accepted the ID %q", id)
		}
	}
}

func TestHostOf(t *testing.T) {
	sessions := []SavedSession{
		{SessionID: "one", Host: "a"},
		{SessionID: "one", Host: "a"},
		{SessionID: "two", Host: "a"},
		{SessionID: "two", Host: "b"},
	}
	if host, err := hostOf("one", sessions); err != nil || host != "a" {
		t.Errorf("one = %q, %v", host, err)
	}
	for _, id := range []string{"two", "none"} {
		if host, err := hostOf(id, sessions); err == nil {
			t.Errorf("%s = %q, want an error", id, host)
		}
	}
}
