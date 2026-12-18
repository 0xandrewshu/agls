package main

import (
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

func TestSortSessions(t *testing.T) {
	s := []SavedSession{
		{SessionID: "1", Host: "box", CWD: "/a"},
		{SessionID: "2", Host: localName, CWD: "/b"},
		{SessionID: "3", Host: localName, CWD: "/a", ModifiedAtMS: 1},
		{SessionID: "4", Host: localName, CWD: "/a", ModifiedAtMS: 2},
	}
	sortSessions(s)
	var order string
	for _, v := range s {
		order += v.SessionID
	}
	if order != "4321" {
		t.Errorf("order = %s, want 4321", order)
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
	trace, err := remoteTraceCommand("abc-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, command, help, want string
		exit                      int
	}{
		{"sessions", sessionsCommand, usage, "sessions --json", 0},
		{"sessions that ask everyone", sessionsCommand, "Usage: agls sessions [--json] [HOST...]", "sessions --json local", 0},
		{"traces", trace, usage, "traces abc-1", 0},
		{"too old for sessions", sessionsCommand, "Usage: agls [--json]", "too old for sessions", 1},
		{"too old for traces", trace, "Usage: agls [--json]", "too old for traces", 1},
		{"not installed", sessionsCommand, "", "", 127},
	} {
		out, exit := fakeRemote(t, c.command, c.help)
		if exit != c.exit || !strings.Contains(out, c.want) {
			t.Errorf("%s: %q, exit %d; want %q, exit %d", c.name, out, exit, c.want, c.exit)
		}
	}
	for _, id := range []string{"", "a b", "x';id;'", "$(id)", "-o"} {
		if _, err := remoteTraceCommand(id); err == nil {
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
