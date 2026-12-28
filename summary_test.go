package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExcerpt(t *testing.T) {
	long := strings.Repeat("x", 5000)
	got := excerpt([]message{
		{1, "user", "goal", ""},
		{1, "agent", "ok", ""},
		{2, "user", "dropped", ""},
		{3, "user", "three", ""},
		{4, "user", long, ""},
		{4, "agent", long, ""},
		{5, "user", "five", ""},
		{5, "agent", long, ""},
		{5, "agent", "the end", ""},
	})
	var texts []string
	for _, m := range got {
		texts = append(texts, m.Text)
	}
	if len(got) != 7 || texts[0] != "goal" || texts[1] != "ok" || texts[2] != "three" {
		t.Fatalf("got %d messages: %.60q", len(got), texts)
	}
	if n := len(texts[3]); n != promptChars {
		t.Errorf("long prompt has %d characters", n)
	}
	if n := len(texts[4]); n != replyChars+3 {
		t.Errorf("earlier reply has %d characters", n)
	}
	if n := len(texts[6]); n != latestReplyChars+3 || !strings.HasSuffix(texts[6], "x\nthe end") {
		t.Errorf("latest reply has %d characters, ending in %q", n, texts[6][n-10:])
	}
	if excerpt(nil) != nil {
		t.Error("no messages gave an excerpt")
	}
}

var testNow = time.UnixMilli(1_700_000_000_000)

func testEntries() []summaryEntry {
	entry := func(project, status string, messages ...message) summaryEntry {
		return summaryEntry{LiveTrace: LiveTrace{
			Host: localName, AgentCLI: "claude", ProjectName: project, GitBranch: "main", Status: status, ElapsedSecs: 120,
		}, messages: messages, file: transcriptFile{100, testNow.Add(-2 * time.Minute).UnixMilli()}}
	}
	return []summaryEntry{
		entry("shop", "busy", message{1, "user", "Fix\nthe \x1b[2Jcart", ""}, message{1, "agent", "Looking.\n\nFound it.", ""}),
		entry("api", "idle", message{1, "user", "old", ""}, message{1, "agent", "old reply", ""}, message{2, "user", "Add a test", ""}),
		entry("new", "idle"),
	}
}

func TestPrintSummaryQuotes(t *testing.T) {
	entries := testEntries()
	sortSummary(entries)
	var out bytes.Buffer
	if err := printSummary(&out, entries, summaryView{now: testNow}); err != nil {
		t.Fatal(err)
	}
	const want = `3 agents: 2 idle, 1 working

IDLE     api · local · main · claude · last active 2m ago
  Asked  Add a test

IDLE     new · local · main · claude · last active 2m ago
  Note   no messages yet

WORKING  shop · local · main · claude · last active 2m ago
  Asked  Fix the ?[2Jcart
  Said   Found it.
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", &out, want)
	}
}

func TestPrintSummaryAI(t *testing.T) {
	entries := testEntries()
	err := addSummaries(entries, func(request []byte) ([]aiSummary, error) {
		if s := string(request); !strings.Contains(s, "Add a test") || !strings.Contains(s, `"machine":"local"`) || strings.Contains(s, `"n":3`) {
			t.Errorf("request: %s", s)
		}
		return []aiSummary{
			{N: 1, Doing: "Fixing the cart", Asks: []aiAsk{{"do", "nothing, it's busy"}}},
			{N: 2, Doing: "Adding a\ntest", Asks: []aiAsk{{"choose", "a \x1b]0;name"}, {"run", "the tests"}}},
			{N: 3, Doing: "Invented"}, // wasn't in the request
			{N: 9, Doing: "Unknown agent"},
		}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sortSummary(entries)
	var out bytes.Buffer
	if err := printSummary(&out, entries, summaryView{now: testNow}); err != nil {
		t.Fatal(err)
	}
	const want = `3 agents: 1 waiting, 1 idle, 1 working

QUICK (1, a few minutes each)
  PROJECT  MACHINE  LAST ACTIVE  NEEDS
  api      local    2m           Choose: a ?]0;name (+1 more)

NOT SUMMARIZED (1, no summary from the model)
  PROJECT  MACHINE  LAST ACTIVE  LAST MESSAGE
  new      local    2m           no messages yet

WORKING (1)
  PROJECT  MACHINE  LAST ACTIVE  DOING
  shop     local    2m           Fixing the cart
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", &out, want)
	}

	entries = testEntries()
	if err := addSummaries(entries, func([]byte) ([]aiSummary, error) { return nil, nil }, nil); err == nil {
		t.Error("an empty reply is no error")
	}
	if err := addSummaries(entries[2:], func([]byte) ([]aiSummary, error) { return nil, errors.New("asked") }, nil); err != nil {
		t.Error("asked the model about agents with no messages")
	}
}

func TestAddSummariesInBatches(t *testing.T) {
	for _, n := range []int{agentsPerRequest, 22, 200} {
		entries := make([]summaryEntry, n)
		for i := range entries {
			entries[i].messages = []message{{1, "user", "hi", ""}}
		}
		var requests atomic.Int32
		err := addSummaries(entries, func(request []byte) ([]aiSummary, error) {
			requests.Add(1)
			var batch []agentInput
			if err := json.Unmarshal(request, &batch); err != nil {
				return nil, err
			}
			if batch[0].N == 1 && n > agentsPerRequest {
				return nil, errors.New("overloaded")
			}
			out := []aiSummary{{N: 1, Doing: "another batch's"}}
			for _, a := range batch {
				out = append(out, aiSummary{N: a.N, Doing: fmt.Sprint("agent ", a.N)})
			}
			return out, nil
		}, nil)
		if (err != nil) != (n > agentsPerRequest) || requests.Load() > maxRequests {
			t.Errorf("%d agents: %d requests, %v", n, requests.Load(), err)
		}
		failed := 0
		for i, e := range entries {
			if e.ai == nil {
				failed++
			} else if want := fmt.Sprint("agent ", i+1); e.ai.Doing != want {
				t.Errorf("%d agents: got %q, want %q", n, e.ai.Doing, want)
			}
		}
		if want := max(agentsPerRequest, n/maxRequests); err != nil && failed != want {
			t.Errorf("%d agents: %d without a summary, want %d", n, failed, want)
		}
	}
}

// fakeClaude puts a claude first in the PATH that saves its arguments and input.
func fakeClaude(t *testing.T, reply string, exit string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	writeFile(t, filepath.Join(dir, "reply"), reply)
	writeFile(t, filepath.Join(dir, "claude"), "#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+dir+"/args'\ncat > '"+dir+
		"/input'\necho \"nested=$CLAUDECODE\" >> '"+dir+"/args'\ncat '"+dir+"/reply'\nexit "+exit+"\n")
	if err := os.Chmod(filepath.Join(dir, "claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestAskClaude(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	steps := 0
	dir := fakeClaude(t, `{"type":"stream_event","event":{"delta":{"partial_json":"{\"agents\":[{\"n"}}}
{"type":"stream_event","event":{"delta":{"partial_json":"\":1,"}}}
{"type":"result","is_error":false,"result":"","structured_output":{"agents":[{"n":1,"doing":"a","asks":[{"kind":"run","ask":"b"}],"effort":"long"}]}}
`, "0")
	got, err := askClaude(context.Background(), []byte("private words"), func() { steps++ })
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], aiSummary{1, "a", []aiAsk{{"run", "b"}}, effortLong, nil, nil}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if steps != 1 {
		t.Errorf("%d steps for one agent", steps)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	input, _ := os.ReadFile(filepath.Join(dir, "input"))
	if string(input) != "private words" || strings.Contains(string(args), "private words") {
		t.Errorf("the conversation belongs in stdin only; input %q, arguments:\n%s", input, args)
	}
	for _, want := range []string{"--tools\n\n", "--safe-mode\n", "--strict-mcp-config\n", "--no-session-persistence\n", "nested=\n"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("no %q in:\n%s", want, args)
		}
	}

	for _, c := range []struct{ reply, exit, want string }{
		{`{"type":"result","is_error":true,"result":"Not logged in"}` + "\n", "1", "claude failed: Not logged in"},
		{"", "1", "claude failed: exit status 1"},
		{"oops\n", "0", "no result"},
		{`{"type":"result","result":"Sure!"}` + "\n", "0", "no summaries"},
	} {
		fakeClaude(t, c.reply, c.exit)
		if _, err := askClaude(context.Background(), nil, func() {}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", c.reply, err, c.want)
		}
	}
}

// Conversations may be sent only if the config says so.
func TestSummaryAI(t *testing.T) {
	for _, c := range []struct {
		config string
		want   bool
		notice string
	}{
		{"", false, "enable_ai = true"},
		{"[summary]\nenable_ai = false", false, "enable_ai = true"},
		{"[summary]\nenable_ai = true", true, ""},
		{"[summary]\nenable_ai = true\ntypo = 1", false, "typo"},
	} {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		if c.config != "" {
			writeFile(t, filepath.Join(dir, "agls", "config.toml"), c.config)
		}
		got, notice := summaryAI()
		if got != c.want || !strings.Contains(notice, c.notice) || (notice == "") != c.want {
			t.Errorf("%q: %t, %q", c.config, got, notice)
		}
	}
}

func TestSummaryColors(t *testing.T) {
	var out bytes.Buffer
	if err := printSummary(&out, testEntries(), summaryView{now: testNow, colors: true}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\x1b[1;38;5;117mIDLE    \x1b[0m \x1b[38;5;221mapi\x1b[0m · \x1b[38;5;141mlocal\x1b[0m · main",
		"\x1b[1;38;5;71mWORKING \x1b[0m ", "\x1b[38;5;77mlast active 2m ago\x1b[0m\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in %q", want, &out)
		}
	}
}

// Another machine's agls filters a transcript if it can, or sends the file.
func TestConversationFormat(t *testing.T) {
	format, err := conversationFormat()
	if err != nil {
		t.Fatal(err)
	}
	const record = `{"role":"user","text":"hi","turn":1}`
	for name, input := range map[string]string{
		"file":     `{"type":"user","origin":{"kind":"human"},"message":{"content":"hi"}}`,
		"filtered": record,
	} {
		got := readTraces([]Session{{SessionID: "a", Transcript: "/t"}}, format,
			func(Session) (io.Reader, error) { return strings.NewReader(input + "\n"), nil }, func(int, LiveTrace) {})
		if len(got[0].Trace) != 1 || string(got[0].Trace[0]) != record {
			t.Errorf("%s: got %s, %s", name, got[0].Trace, got[0].Error)
		}
	}

	command, err := remoteTraceCommand("abc-1", defaultBase)
	if err != nil || !strings.Contains(command, "exec agls trace -k full_agents --all-hosts=false abc-1;;") {
		t.Errorf("command %s, %v", command, err)
	}
}

func TestLastActive(t *testing.T) {
	for _, c := range []struct {
		ago        time.Duration
		text, code string
	}{
		{-time.Minute, "0s", "38;5;77"}, // a clock that's ahead
		{4 * time.Minute, "4m", "38;5;77"},
		{5 * time.Minute, "5m", "38;5;71"},
		{2 * time.Hour, "2h00m", "38;5;108"},
		{7 * time.Hour, "7h00m", "38;5;102"},
		{50 * time.Hour, "2d02h", "38;5;242"},
	} {
		e := testEntries()[:1]
		e[0].file.modifiedAtMS = testNow.Add(-c.ago).UnixMilli()
		var out bytes.Buffer
		if err := printSummary(&out, e, summaryView{now: testNow, colors: true}); err != nil {
			t.Fatal(err)
		}
		if want := "\x1b[" + c.code + "mlast active " + c.text + " ago\x1b[0m"; !strings.Contains(out.String(), want) {
			t.Errorf("no %q in %q", want, &out)
		}
	}
	e := testEntries()[:1]
	e[0].file = transcriptFile{}
	var out bytes.Buffer
	if err := printSummary(&out, e, summaryView{now: testNow, colors: true}); err != nil || strings.Contains(out.String(), "last active") {
		t.Errorf("unknown: %q, %v", &out, err)
	}
}

func TestSummarizerIsNoAgent(t *testing.T) {
	procs := parsePS(`
   10     1 ttys001  0.0  1024 05:00 /home/me/.local/bin/agls summary -a
   11    10 ttys001  0.0  1024 05:00 claude
   20     1 ttys002  0.0  1024 05:00 claude
   21    20 ttys002  0.0  1024 05:00 agls live
`)
	if got := findAgents(procs); len(got) != 1 || got[0].proc.PID != 20 {
		t.Errorf("agents: %+v", got)
	}
}

func TestSummaryTakesNoArguments(t *testing.T) {
	if err := summary([]string{"abc-1"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Errorf("err = %v", err)
	}
}

func TestPrintSummaryGroups(t *testing.T) {
	entry := func(project, host, status string, ago time.Duration, ai aiSummary) summaryEntry {
		return summaryEntry{
			LiveTrace: LiveTrace{Host: host, AgentCLI: "codex", ProjectName: project, Status: status},
			ai:        &ai, file: transcriptFile{1, testNow.Add(-ago).UnixMilli()},
		}
	}
	ask := func(effort, text string) aiSummary {
		return aiSummary{Doing: "d", Asks: []aiAsk{{"label", text}, {"run", "more"}}, Effort: effort}
	}
	entries := []summaryEntry{
		entry("a", "one", "idle", time.Minute, ask("quick", "new")),
		entry("b", "one", "idle", time.Hour, ask("quick", "old")),
		entry("c", "two", "idle", time.Second, ask("quick", "on an idle machine")),
		entry("d", "two", "idle", time.Minute, ask(effortLong, "pairs")),
		entry("e", "one", "waiting", time.Minute, aiSummary{Doing: "d"}),
		entry("f", "one", "idle", time.Minute, aiSummary{Doing: "finished"}),
	}
	entries[3].links = []link{{linkBlocker, "u1"}, {linkBlocker, "u2"}, {linkPR, "u3"}}
	idle := idleHosts([]hostStatus{{Name: "one", OK: true}, {Name: "two", OK: true}, {Name: "down"}},
		[]Session{{Host: "one", Status: "busy"}, {Host: "two", Status: "idle"}})
	var out bytes.Buffer
	if err := printSummary(&out, entries, summaryView{now: testNow, idle: idle}); err != nil {
		t.Fatal(err)
	}
	const want = `6 agents: 5 waiting, 1 idle · nothing working on: two

QUICK (4, a few minutes each)
  PROJECT  MACHINE  LAST ACTIVE  NEEDS
  c        two      1s           Label: on an idle machine (+1 more)

  b        one      1h00m        Label: old (+1 more)

  a        one      1m           Label: new (+1 more)

  e        one      1m           Answer: a prompt in its terminal

LONG (1, needs a sitting)
  PROJECT  MACHINE  LAST ACTIVE  NEEDS
  d        two      1m           Label: pairs (+1 more)
      blocker  u1
      blocker  u2
      PR       u3

NOTHING NEEDED (1): f (one)
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", &out, want)
	}
	out.Reset()
	if err := printSummary(&out, entries, summaryView{now: testNow, verbose: true}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"      doing    d\n      also     Run: more\n", "1m           finished\n      on       codex\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, &out)
		}
	}
}

func TestAskText(t *testing.T) {
	for ask, want := range map[aiAsk]string{
		{"run", "Run the tests"}:           "Run: the tests",
		{"label", "label: pairs"}:          "Label: pairs",
		{"run", "running jobs"}:            "Run: running jobs",
		{"Rotate", "the key"}:              "Rotate: the key",
		{"far too long a word", "the key"}: "the key",
		{"do", "do"}:                       "Do: do",
		{"", "a thing"}:                    "a thing",
	} {
		if got := ask.text(); got != want {
			t.Errorf("%v: got %q, want %q", ask, got, want)
		}
	}
}

// summary_short_url is only the default: a flag wins, either way.
func TestShortURLs(t *testing.T) {
	for _, c := range []struct {
		config string
		args   []string
		want   bool
	}{
		{"", nil, false},
		{"summary_short_url = true", nil, true},
		{"summary_short_url = true", []string{"-s=false"}, false},
		{"summary_short_url = false", []string{"--short-urls"}, true},
		{"summary_short_url = true\nx = ", nil, false},
	} {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		writeFile(t, filepath.Join(dir, "agls", "config.toml"), c.config)
		flags := flag.NewFlagSet("", flag.ContinueOnError)
		short := boolFlag(flags, "short-urls", "s", "")
		if err := flags.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		if got := shortURLs(flags, *short); got != c.want {
			t.Errorf("%q %q: %v", c.config, c.args, got)
		}
	}
}
