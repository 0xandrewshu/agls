package agent

import (
	"path/filepath"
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
	procs := ParsePS(`
    1     0 ??       0.0   100 10:00 /sbin/launchd
   10     1 ttys000  4.2  2048 03:33 claude --resume
   11    10 ttys000  0.0  1024 00:01 /bin/zsh -c make
   12    11 ttys000  0.0  1024 00:01 claude -p hi
   20     1 ttys001  0.0  1024 05:00 node /opt/node/bin/codex
   21    20 ttys001  1.0  4096 05:00 /opt/node/lib/vendor/bin/codex
   30     1 ??       0.0  1024 05:00 /Applications/Claude.app/Contents/MacOS/Claude
   40     1 ??       0.0  1024 05:00 /home/u/.local/share/claude/versions/2.0.0 --x
   50     1 ttys002  0.0  1024 05:00 grep claude
   60     1 ??       0.0  1024 05:00 claude daemon run
   61    60 ttys003  0.0  1024 05:00 claude bg-pty-host --bg-pty-host /tmp/s 80 24 -- claude --bg-spare
   62    61 ttys003  0.0  1024 05:00 claude bg-spare --bg-spare /tmp/s
`)
	got := map[int]string{}
	for _, a := range FindAgents(procs) {
		got[a.Proc.PID] = a.cli
	}
	// A spare is kept until its state says whether it has a conversation.
	want := map[int]string{10: "claude", 12: "claude", 21: "codex", 40: "claude", 62: "claude"}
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
	enrichClaude(&s, root, "")
	if s.SessionID != "abc-1" || s.Model != "model-a" || s.CWD != "/work/p" || s.Status != "busy" {
		t.Errorf("session = %+v", s)
	}

	reused := Session{PID: 10, StartedAtMS: 500000}
	enrichClaude(&reused, root, "")
	if reused.SessionID != "" {
		t.Error("used a record older than the process")
	}
}

// On a machine whose clock since boot stops during sleep, ps reports a start
// hours after the record was written.
func TestEnrichClaudeClockDrift(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "sessions", "10.json"),
		`{"pid":10,"sessionId":"abc-1","startedAt":1000000,"procStart":"65781"}`)
	s := Session{PID: 10, StartedAtMS: 9000000, ElapsedSecs: 60}
	enrichClaude(&s, root, "65781")
	if s.SessionID != "abc-1" || s.StartedAtMS != 1000000 || s.ElapsedSecs != 8060 {
		t.Errorf("session = %+v", s)
	}

	reused := Session{PID: 10, StartedAtMS: 1000000}
	enrichClaude(&reused, root, "70000")
	if reused.SessionID != "" {
		t.Error("used the record of an earlier process with the same PID")
	}

	// A macOS record's procStart is a date, so the times decide.
	writeFile(t, filepath.Join(root, "sessions", "11.json"),
		`{"pid":11,"sessionId":"abc-2","startedAt":1000000,"procStart":"Thu Jan  1 00:16:40 1970"}`)
	dated := Session{PID: 11, StartedAtMS: 1000000}
	enrichClaude(&dated, root, "65781")
	if dated.SessionID != "abc-2" {
		t.Error("rejected a record whose procStart isn't in ticks")
	}
}

func TestParseStartTicks(t *testing.T) {
	stat := "10 (a (b) c) S 1 10 10 0 -1 4194304 1 2 3 4 5 6 7 8 20 0 11 0 65781 123 456"
	if got := parseStartTicks(stat); got != "65781" {
		t.Errorf("parseStartTicks = %q, want 65781", got)
	}
	if got := parseStartTicks(""); got != "" {
		t.Errorf("parseStartTicks of nothing = %q", got)
	}
}

func TestEnrichClaudeBackground(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "sessions", "10.json"), `{"pid":10,"startedAt":100000,"kind":"bg"}`)
	s := Session{PID: 10, StartedAtMS: 99000, TTY: "ttys003"}
	enrichClaude(&s, root, "")
	if !s.Background || s.TTY != "" {
		t.Errorf("session = %+v", s)
	}
}

func TestIsClaudeService(t *testing.T) {
	for command, want := range map[string]bool{
		"claude daemon run":                                  true,
		"/usr/bin/claude daemon run --origin transient":      true,
		"node /opt/bin/claude daemon run":                    true,
		"claude bg-pty-host --bg-pty-host /tmp/s 80 24 -- x": true,
		"claude --daemon-worker x":                           true,
		// Prompts, as ps shows them.
		"claude daemon keeps crashing":   false,
		"claude daemon run keeps dying":  false,
		"claude bg-pty-host is slow":     false,
		"claude fix the --daemon-worker": false,
		"claude":                         false,
	} {
		if got := isClaudeService("claude", command); got != want {
			t.Errorf("%q = %t", command, got)
		}
	}
}

func TestIsUnusedSpare(t *testing.T) {
	const spare = "claude bg-spare --bg-spare /tmp/s/spare/a.sock"
	for _, c := range []struct {
		s    Session
		want bool
	}{
		{Session{Command: spare, CWD: "/tmp/s/spare"}, true},
		{Session{Command: spare, CWD: "/work/p"}, false}, // used, with no record to read
		{Session{Command: spare}, false},                 // folder unknown
		{Session{Command: spare, CWD: "/work/spare", SessionID: "abc-1"}, false},
		{Session{Command: "claude", CWD: "/work/spare"}, false},
	} {
		if got := isUnusedSpare(c.s); got != c.want {
			t.Errorf("isUnusedSpare(%+v) = %t", c.s, got)
		}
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
	thread := func(id, cwd string, after time.Duration) CodexThread {
		return CodexThread{path: "/r/sessions/2026/01/02/" + id, Meta: codexMeta{ID: id, CWD: cwd, Timestamp: start.Add(after)}}
	}
	terminal := func(command, cwd string) *Session {
		return &Session{Command: command, CWD: cwd, StartedAtMS: start.UnixMilli()}
	}
	for name, c := range map[string]struct {
		terminals []*Session
		threads   []CodexThread
		want      []string
	}{
		"one match":     {[]*Session{terminal("codex", "/a")}, []CodexThread{thread("t1", "/a", time.Second)}, []string{"t1"}},
		"other dir":     {[]*Session{terminal("codex", "/a")}, []CodexThread{thread("t1", "/b", time.Second)}, []string{""}},
		"resumed old":   {[]*Session{terminal("codex", "/a")}, []CodexThread{thread("t1", "/a", -time.Hour)}, []string{""}},
		"resume by id":  {[]*Session{terminal("codex resume t1", "/a")}, []CodexThread{thread("t1", "/a", -time.Hour)}, []string{"t1"}},
		"two sessions":  {[]*Session{terminal("codex", "/a")}, []CodexThread{thread("t1", "/a", time.Second), thread("t2", "/a", 2*time.Second)}, []string{""}},
		"two terminals": {[]*Session{terminal("codex", "/a"), terminal("codex", "/a")}, []CodexThread{thread("t1", "/a", time.Second)}, []string{"", ""}},
		"moved on":      {[]*Session{terminal("codex", "/a")}, []CodexThread{thread("t1", "/a", time.Second), thread("t2", "/a", time.Hour)}, []string{""}},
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
