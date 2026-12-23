package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseElapsed(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"00:07":      7 * time.Second,
		"51:41":      51*time.Minute + 41*time.Second,
		"06:31:09":   6*time.Hour + 31*time.Minute + 9*time.Second,
		"2-01:00:00": 49 * time.Hour,
	} {
		if got, err := parseElapsed(in); err != nil || got != want {
			t.Errorf("parseElapsed(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseElapsed("soon"); err == nil {
		t.Error("parseElapsed accepted garbage")
	}
}

func TestFindAgents(t *testing.T) {
	procs := parsePS(`
    1     0 ??       0.0   100 10:00 /sbin/launchd
   10     1 ttys000  4.2  2048 03:33 claude --resume
   11    10 ttys000  0.0  1024 00:01 /bin/zsh -c make
   12    11 ttys000  0.0  1024 00:01 claude -p hi
   20     1 ttys001  0.0  1024 05:00 node /opt/node/bin/codex
   21    20 ttys001  1.0  4096 05:00 /opt/node/lib/vendor/bin/codex
   30     1 ??       0.0  1024 05:00 /Applications/Claude.app/Contents/MacOS/Claude
   40     1 ??       0.0  1024 05:00 /home/u/.local/share/claude/versions/2.0.0 --x
   50     1 ttys002  0.0  1024 05:00 grep claude
`)
	got := map[int]string{}
	for _, a := range findAgents(procs) {
		got[a.proc.PID] = a.cli
	}
	want := map[int]string{10: "claude", 12: "claude", 21: "codex", 40: "claude"}
	if len(got) != len(want) {
		t.Fatalf("agents = %v, want %v", got, want)
	}
	for pid, cli := range want {
		if got[pid] != cli {
			t.Errorf("pid %d = %q, want %q", pid, got[pid], cli)
		}
	}
	// The nested agent has its own entry, so it isn't also a child.
	if c := descendants(procs, 10); len(c) != 1 || c[0].PID != 11 {
		t.Errorf("descendants = %+v, want only pid 11", c)
	}
}

func TestParseLsof(t *testing.T) {
	f := parseLsof("p7\nfcwd\nn/work/a b\nf12\nn/tmp/x\np8\nfcwd\nn/work/c\n")
	if f[7].cwd != "/work/a b" || len(f[7].paths) != 1 || f[8].cwd != "/work/c" {
		t.Errorf("parseLsof = %+v", f)
	}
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

func TestEnrichClaude(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "sessions", "10.json"),
		`{"pid":10,"sessionId":"abc-1","cwd":"/work/p","startedAt":100000,"status":"busy","version":"2.0.0"}`)
	writeFile(t, filepath.Join(root, "projects", "-work-p", "abc-1.jsonl"),
		`{"type":"assistant","message":{"model":"model-a"}}
{"type":"assistant","isSidechain":true,"message":{"model":"model-sub"}}
{"type":"assistant","message":{"model":"<synthetic>"}}
`)
	s := Session{PID: 10, StartedAtMS: 99000}
	enrichClaude(&s, root)
	if s.SessionID != "abc-1" || s.Model != "model-a" || s.CWD != "/work/p" || s.Status != "busy" {
		t.Errorf("session = %+v", s)
	}

	reused := Session{PID: 10, StartedAtMS: 500000}
	enrichClaude(&reused, root)
	if reused.SessionID != "" {
		t.Error("used a record older than the process")
	}
}

func TestEnrichCodex(t *testing.T) {
	root := t.TempDir()
	day := filepath.Join(root, "sessions", "2026", "01", "02")
	top := filepath.Join(day, "rollout-main.jsonl")
	sub := filepath.Join(day, "rollout-sub.jsonl")
	writeFile(t, top, `{"type":"session_meta","payload":{"id":"main-id","cwd":"/work/p","cli_version":"1.0","source":"cli"}}
{"type":"turn_context","payload":{"model":"model-c"}}
{"type":"event_msg","payload":{"type":"task_started"}}
`)
	writeFile(t, sub, `{"type":"session_meta","payload":{"id":"sub-id","source":{"subagent":{}}}}
`)
	var s Session
	enrichCodex(&s, []string{"/dev/null", sub, top})
	if s.SessionID != "main-id" || s.Model != "model-c" || s.Status != "busy" || s.ConfigRoot != root {
		t.Errorf("session = %+v", s)
	}
}

func TestLinkCodex(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	thread := func(id, cwd string, after time.Duration) codexThread {
		return codexThread{path: "/r/sessions/2026/01/02/" + id, meta: codexMeta{ID: id, CWD: cwd, Timestamp: start.Add(after)}}
	}
	terminal := func(command, cwd string) *Session {
		return &Session{Command: command, CWD: cwd, StartedAtMS: start.UnixMilli()}
	}
	for name, c := range map[string]struct {
		terminals []*Session
		threads   []codexThread
		want      []string
	}{
		"one match":     {[]*Session{terminal("codex", "/a")}, []codexThread{thread("t1", "/a", time.Second)}, []string{"t1"}},
		"other dir":     {[]*Session{terminal("codex", "/a")}, []codexThread{thread("t1", "/b", time.Second)}, []string{""}},
		"resumed old":   {[]*Session{terminal("codex", "/a")}, []codexThread{thread("t1", "/a", -time.Hour)}, []string{""}},
		"resume by id":  {[]*Session{terminal("codex resume t1", "/a")}, []codexThread{thread("t1", "/a", -time.Hour)}, []string{"t1"}},
		"two sessions":  {[]*Session{terminal("codex", "/a")}, []codexThread{thread("t1", "/a", time.Second), thread("t2", "/a", 2*time.Second)}, []string{""}},
		"two terminals": {[]*Session{terminal("codex", "/a"), terminal("codex", "/a")}, []codexThread{thread("t1", "/a", time.Second)}, []string{"", ""}},
		"moved on":      {[]*Session{terminal("codex", "/a")}, []codexThread{thread("t1", "/a", time.Second), thread("t2", "/a", time.Hour)}, []string{""}},
	} {
		linkCodex(c.terminals, c.threads)
		for i, s := range c.terminals {
			if s.SessionID != c.want[i] {
				t.Errorf("%s: terminal %d session = %q, want %q", name, i, s.SessionID, c.want[i])
			}
		}
	}
}

func TestBackgroundCodexSessions(t *testing.T) {
	day := filepath.Join(t.TempDir(), "sessions", "2026", "01", "02")
	var paths []string
	for id, event := range map[string]string{"working": "task_started", "done": "task_complete"} {
		path := filepath.Join(day, "rollout-"+id+".jsonl")
		writeFile(t, path, `{"type":"session_meta","payload":{"id":"`+id+`","cwd":"/a","source":"cli"}}
{"type":"event_msg","payload":{"type":"`+event+`"}}
`)
		paths = append(paths, path)
	}
	got := addCodexServerSessions(nil, map[int]Session{7: {AgentCLI: "codex", PID: 7}}, openThreads(7, paths))
	if len(got) != 1 || got[0].SessionID != "working" || !got[0].Background || got[0].PID != 7 {
		t.Errorf("sessions = %+v, want only the busy one", got)
	}
	if !isAppServer("/x/codex app-server --listen unix://") || isAppServer("codex resume abc") {
		t.Error("isAppServer misclassified a command")
	}
}

func TestTableColumns(t *testing.T) {
	s := Session{AgentCLI: "claude", PID: 42, MemMB: 7}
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
