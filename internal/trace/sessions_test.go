package trace

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"agls/internal/remote"

	"agls/internal/agent"

	"agls/internal/cli"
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
	markLive(sessions, []agent.Session{{AgentCLI: "claude", SessionID: "open"}, {AgentCLI: "codex"}}, true)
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
	markLive(sessions, []agent.Session{{AgentCLI: "codex", SessionID: "open"}, {AgentCLI: "codex"}}, false)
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
	ssh := func(remote.Target, string) ([]byte, error) {
		return []byte(`{"hosts": [{"name": "local", "ok": true, "live_error": "no ps"}], "sessions": [{"session_id": "a"}]}`), nil
	}
	from := remote.Source[SavedSession]{SetHost: func(s *SavedSession, host string) { s.Host = host }}
	statuses, sessions := remote.QueryHosts([]remote.Target{{Name: "box"}}, ssh, from)
	if !statuses[0].OK || statuses[0].LiveError != "no ps" || len(sessions) != 1 {
		t.Errorf("got %+v, %+v", statuses, sessions)
	}
}

func TestSortSessions(t *testing.T) {
	s := []SavedSession{
		{SessionID: "1", Host: "web", CWD: "/a", ModifiedAtMS: 9},
		{SessionID: "2", Host: "box", CWD: "/z"},
		{SessionID: "3", Host: cli.LocalName, ModifiedAtMS: 5}, // no known project
		{SessionID: "4", Host: cli.LocalName, CWD: "/b", ModifiedAtMS: 4},
		{SessionID: "5", Host: cli.LocalName, CWD: "/a", ModifiedAtMS: 1},
		{SessionID: "6", Host: cli.LocalName, CWD: "/a", ModifiedAtMS: 3},
		{SessionID: "7", Host: cli.LocalName, CWD: "/a", ModifiedAtMS: 3},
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
	err := ListSessions([]string{"-s", "size"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--sort must be") {
		t.Errorf("err = %v", err)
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
