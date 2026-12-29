package trace

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"agls/internal/agent"

	"agls/internal/cli"
)

func TestTraceOnDisk(t *testing.T) {
	claude, codex := t.TempDir(), t.TempDir()
	claudePath := filepath.Join(claude, "projects", "-work-p", "abc-1.jsonl")
	codexPath := filepath.Join(codex, "sessions", "2026", "01", "02", "rollout-2026-01-02T03-04-05-dead-beef.jsonl")
	writeFile(t, claudePath, "{}\n")
	writeFile(t, codexPath, "{}\n")
	for id, want := range map[string]string{
		"abc-1":     claudePath,
		"dead-beef": codexPath,
		"beef":      "", // part of an ID
		"missing":   "",
	} {
		if got := traceOnDisk(id, claude, codex); got != want {
			t.Errorf("traceOnDisk(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestRunningTrace(t *testing.T) {
	sessions := []agent.Session{
		{SessionID: "a", CWD: "/one", Transcript: "/t/a"},
		{SessionID: "c", CWD: "/two", Transcript: "/t/c"},
		{SessionID: "b", CWD: "/two", Transcript: "/t/b"},
		{CWD: "/one"}, // no transcript yet
	}
	for _, c := range []struct {
		id    string
		index int
		cwd   string
		want  string
	}{
		{"b", 0, "", "/t/b"},
		{"", 0, "/one", "/t/a"},
		{"", 1, "/one", "/t/a"},
		{"", 0, "/two", ""}, // ambiguous
		{"", 1, "/two", "/t/b"},
		{"", 2, "/two", "/t/c"},
		{"", 3, "/two", ""},   // past the end
		{"", 0, "/three", ""}, // none
		{"", 1, "/three", ""},
		{"z", 0, "", ""},
	} {
		got, err := runningTrace(sessions, c.id, c.index, c.cwd)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("runningTrace(%q, %d, %q) = %q, %v; want %q", c.id, c.index, c.cwd, got, err, c.want)
		}
	}
}

func TestParseIndex(t *testing.T) {
	for arg, want := range map[string]int{
		"1": 1, "12": 12, "0": 0,
		"": -1, "-1": -1, "+1": -1, "1a": -1, "0199a4e2-5c3d-7f10-b2e8-41d6a9c0e7f3": -1,
	} {
		got, ok := parseIndex(arg)
		if ok != (want >= 0) || ok && got != want {
			t.Errorf("parseIndex(%q) = %d, %v; want %d", arg, got, ok, want)
		}
	}
}

// An index is only for this directory, so it can't go with other machines.
func TestTracesIndexIsLocal(t *testing.T) {
	for _, args := range [][]string{{"1", "-a"}, {"1", "-H", "box"}} {
		err := Run(args, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "needs a session ID") {
			t.Errorf("trace %v: %v", args, err)
		}
	}
}

func TestRunningTraceListsAgents(t *testing.T) {
	_, err := runningTrace([]agent.Session{
		{SessionID: "bb", AgentCLI: "codex", CWD: "/p", Transcript: "/t/b"},
		{SessionID: "a", AgentCLI: "claude", CWD: "/p", Transcript: "/t/a"},
	}, "", 0, "/p")
	want := "several agents are running in this directory; pass a session ID or index (#):\n" +
		"  #  SESSION ID  AGENT\n" +
		"  1  a           claude\n" +
		"  2  bb          codex"
	if err == nil || err.Error() != want {
		t.Errorf("got %v; want %s", err, want)
	}
}

// The `jq` blocks in docs/trace-recipes.md, which `agls jq` prints, must
// give the same result for both agents' formats.
func TestTraceRecipes(t *testing.T) {
	long := strings.Repeat("a", 100) + "MIDDLE" + strings.Repeat("z", 100)

	claude := `{"type":"user","origin":{"kind":"human"},"message":{"content":"hi"}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hmm"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"` + long[:150] + `"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"out"}]}}
{"type":"user","isMeta":true,"message":{"content":"injected"}}
{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"` + long[150:] + `"}]}}
{"type":"attachment","attachment":{"type":"queued_command","origin":{"kind":"human"},"prompt":"more"}}
{"type":"last-prompt"}
{"type":"unfinished`
	codex := `{"type":"session_meta","payload":{}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"injected"}]}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"hi"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"Text","text":"` + long[:150] + `"}]}}}
{"type":"response_item","payload":{"type":"custom_tool_call","name":"Bash","input":{"command":"ls"}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"Text","text":"` + long[150:] + `"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"more"}]}}}
`
	joined := long[:150] + "\n" + long[150:]
	want := map[string]string{
		"user": `{"role":"user","text":"hi","turn":1}` + "\n" + `{"role":"user","text":"more","turn":2}` + "\n",
		"full_agents": `{"role":"user","text":"hi","turn":1}` + "\n" +
			`{"role":"agent","text":"` + long[:150] + `","turn":1}` + "\n" +
			`{"role":"agent","text":"` + long[150:] + `","turn":1}` + "\n" +
			`{"role":"user","text":"more","turn":2}` + "\n",
		// The same without any job; TestJobsFromTranscript has those.
		"full_jobs": `{"role":"user","text":"hi","turn":1}` + "\n" +
			`{"role":"agent","text":"` + long[:150] + `","turn":1}` + "\n" +
			`{"role":"agent","text":"` + long[150:] + `","turn":1}` + "\n" +
			`{"role":"user","text":"more","turn":2}` + "\n",
		// The two replies are joined with a newline before being cut.
		"short_agents": `{"role":"user","text":"hi","turn":1}` + "\n" +
			`{"role":"agent","text":"` + joined[:100] + `\n  [...]\n  ` + strings.ReplaceAll(joined[len(joined)-100:], "\n", `\n`) + `","turn":1}` + "\n" +
			`{"role":"user","text":"more","turn":2}` + "\n",
		"user,fmt_text":         "user: hi\n\nuser: more\n\n",
		"user,fmt_shell":        "\x1b[97;48;5;237m\x1b[K\x1b[1;32muser:\x1b[22;97m hi\x1b[0m\n\n\x1b[97;48;5;237m\x1b[K\x1b[1;32muser:\x1b[22;97m more\x1b[0m\n\n",
		"user,last_10,fmt_text": "user: hi\n\nuser: more\n\n",
	}
	recipes := ParseRecipes(TraceRecipes)
	if headings := strings.Count(TraceRecipes, "\n## "); len(recipes) != headings {
		t.Fatalf("%d recipes from %d headings", len(recipes), headings)
	}
	for _, r := range recipes {
		if !r.addon && r.key != rawKey && want[r.key] == "" { // TestRawRecipe has that one
			t.Errorf("base filter %s isn't tested", r.key)
		}
	}
	for name, trace := range map[string]string{"claude": claude, "codex": codex} {
		for chain, expected := range want {
			if got := runChain(t, recipes, chain, trace); got != expected {
				t.Errorf("%s, %s:\n%q\nwant\n%q", name, chain, got, expected)
			}
		}
	}
}

// raw keeps every line, and numbers its turns as the other filters do.
func TestRawRecipe(t *testing.T) {
	recipes := ParseRecipes(TraceRecipes)
	trace := `{"type":"session_meta","payload":{}}
{"type":"user","origin":{"kind":"human"},"message":{"content":"hi"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"out"}]}}
{"type":"user","origin":{"kind":"human"},"message":{"content":"more"}}
{"type":"last-prompt"}
`
	for chain, want := range map[string]string{
		"raw": `{"payload":{},"turn":0,"type":"session_meta"}
{"message":{"content":"hi"},"origin":{"kind":"human"},"turn":1,"type":"user"}
{"message":{"content":[{"name":"Bash","type":"tool_use"}]},"turn":1,"type":"assistant"}
{"message":{"content":[{"content":"out","type":"tool_result"}]},"turn":1,"type":"user"}
{"message":{"content":"more"},"origin":{"kind":"human"},"turn":2,"type":"user"}
{"turn":2,"type":"last-prompt"}
`,
		"raw,l1": `{"message":{"content":"more"},"origin":{"kind":"human"},"turn":2,"type":"user"}
{"turn":2,"type":"last-prompt"}
`,
	} {
		if got := runChain(t, recipes, chain, trace); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", chain, got, want)
		}
	}
}

func TestAliases(t *testing.T) {
	recipes := ParseRecipes(TraceRecipes)
	for alias, chain := range map[string]string{
		"full,l10,fshell": "full_agents,last_10,fmt_shell",
		"short,f3,ftext":  "short_agents,first_3,fmt_text",
		"user,l100":       "user,last_100",
	} {
		got, err := ChainScript(recipes, alias)
		want, wantErr := ChainScript(recipes, chain)
		if err != nil || wantErr != nil || got != want {
			t.Errorf("%s isn't %s: %v, %v", alias, chain, err, wantErr)
		}
	}
}

func runChain(t *testing.T, recipes []recipe, chain, trace string) string {
	t.Helper()
	script, err := ChainScript(recipes, chain)
	if err != nil {
		t.Fatalf("%s: %v", chain, err)
	}
	code, err := cli.CompileJQ(script)
	if err != nil {
		t.Fatalf("%s: %v", chain, err)
	}
	var out, warnings strings.Builder
	if err := formatTrace(&out, &warnings, strings.NewReader(trace), code); err != nil || warnings.Len() > 0 {
		t.Fatalf("%s: %v, warnings: %s", chain, err, &warnings)
	}
	return out.String()
}

// A turn is a prompt and all that follows it, however many records that is.
func TestTurnAddons(t *testing.T) {
	var trace strings.Builder
	for i := 1; i <= 12; i++ {
		_, _ = fmt.Fprintf(&trace, `{"type":"user","origin":{"kind":"human"},"message":{"content":"p%d"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"a%d"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"b%d"}]}}
`, i, i, i)
	}
	recipes := ParseRecipes(TraceRecipes)
	for chain, want := range map[string]struct {
		first, last string
		records     int
	}{
		"full_agents,first_10":         {`"p1"`, `"b10"`, 30},
		"full_agents,last_10":          {`"p3"`, `"b12"`, 30},
		"full_agents,last_10,first_10": {`"p3"`, `"b12"`, 30},
		"user,last_10":                 {`"p3"`, `"p12"`, 10},
		"user,last_1":                  {`"p12"`, `"p12"`, 1},
		"full_agents,first_3":          {`"p1"`, `"b3"`, 9},
		"user,first_100":               {`"p1"`, `"p12"`, 12},
		"user,last_100":                {`"p1"`, `"p12"`, 12},
		"user,last_5,first_2":          {`"p8"`, `"p9"`, 2},
	} {
		lines := strings.Split(strings.TrimSpace(runChain(t, recipes, chain, trace.String())), "\n")
		if len(lines) != want.records || !strings.Contains(lines[0], want.first) || !strings.Contains(lines[len(lines)-1], want.last) {
			t.Errorf("%s: %d records, %s ... %s", chain, len(lines), lines[0], lines[len(lines)-1])
		}
	}
}

// Text from a conversation must not reach the terminal as escape sequences, in
// any format, even the colors that fmt_shell itself may use.
func TestConversationCantSendEscapes(t *testing.T) {
	trace := `{"type":"user","origin":{"kind":"human"},"message":{"content":"a\u001b[31mb\u001b]0;t\u0007c\u009b2Jd"}}`
	recipes := ParseRecipes(TraceRecipes)
	for chain, want := range map[string]string{
		"user":           `"a\u001b[31mb\u001b]0;t\u0007c\u009b2Jd"`,
		"user,fmt_text":  "a?[31mb?]0;t?c?2Jd",
		"user,fmt_shell": "a?[31mb?]0;t?c?2Jd",
	} {
		if got := runChain(t, recipes, chain, trace); !strings.Contains(got, want) {
			t.Errorf("%s: %q lacks %q", chain, got, want)
		}
	}
	if got := printable("\x1b[1;31mred\x1b[0m\x1b[K \x1b[2K\x1b[2J\x1b]0;t\a"); got != "\x1b[1;31mred\x1b[0m\x1b[K ?[2K?[2J?]0;t?" {
		t.Errorf("printable: %q", got)
	}
}

func TestChainErrors(t *testing.T) {
	recipes := ParseRecipes(TraceRecipes)
	for _, count := range []string{"N", "0", "101", "", "-1", "+5", "05", "5.0", "abc", "99999999999999999999"} {
		for _, name := range []string{"first_", "last_"} {
			if _, err := ChainScript(recipes, "user,"+name+count); err == nil || !strings.Contains(err.Error(), "from 1 to 100") {
				t.Errorf("%s%s: %v", name, count, err)
			}
		}
	}
	for chain, want := range map[string]string{
		"last_10":                "is an addon",
		"user,raw":               "is a base filter",
		"raw,fmt_text":           "can't format raw",
		"raw,l2,fshell":          "can't format raw",
		"user,f0":                "from 1 to 100",
		"user,l101":              "from 1 to 100",
		"user,fN":                "from 1 to 100",
		"user,foo":               "no filter",
		"user,l":                 "no filter",
		"tool_calls":             "no filter",
		"user,fmt_text,last_10":  "must come last",
		"user,":                  "no filter",
		"user,nope":              "no filter",
		"user,fmt_text,nope":     "must come last",
		"user,fmt_shell,last_10": "must come last",
	} {
		if script, err := ChainScript(recipes, chain); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q; script %q", chain, err, want, script)
		}
	}
}

func TestJQRecipesOutput(t *testing.T) {
	run := func(args ...string) (string, error) {
		var out strings.Builder
		err := JQRecipes(args, &out, io.Discard)
		return out.String(), err
	}
	for _, c := range []struct {
		args         []string
		want, absent string
	}{
		{nil, "addon  last_N        lN      ", "def text"},
		{[]string{"--output-as-jq", "user"}, "def text", "```"},
		{[]string{"--describe", "user"}, "## \"user\" - ", "\"raw\""},
		{[]string{"-d", "raw"}, "```jq", "# Addons"},
		{[]string{"-o", "user,last_7"}, "\n| 7 as $n\n", "```"},
		{[]string{"-d", "last_7"}, "\n7 as $n\n", "10 as $n"},
		{[]string{"-d", "last_N"}, "## \"last_N\", \"lN\" - ", "first_N"},
		{[]string{"-v"}, "## \"raw\" - ", "KEY  "},
	} {
		out, err := run(c.args...)
		if err != nil || !strings.Contains(out, c.want) || strings.Contains(out, c.absent) {
			t.Errorf("%v: %v, want %q and not %q in:\n%s", c.args, err, c.want, c.absent, out)
		}
	}
	for _, args := range [][]string{{"-o", "nope"}, {"-o", ""}, {"-d", "nope"}, {"user"}, {"-v", "-o", "user"}} {
		if out, err := run(args...); err == nil || out != "" {
			t.Errorf("%q: %v, printed %q; want only an error", args, err, out)
		}
	}
}

// A bad key or a clash with -o must fail before any transcript is printed.
func TestTracesFilterKeyErrors(t *testing.T) {
	for _, args := range [][]string{{"-k", "nope"}, {"-k", ""}, {"-k", "user", "-o", "."}} {
		var out strings.Builder
		err := Run(append(args, "some-id"), &out, io.Discard)
		if err == nil || strings.Contains(err.Error(), "some-id") || out.Len() > 0 {
			t.Errorf("%q: %v, printed %q", args, err, out.String())
		}
	}
}

func TestFormatTraceOutput(t *testing.T) {
	code, err := cli.CompileJQ(`.[0].s, {n: length}`)
	if err != nil {
		t.Fatal(err)
	}
	var out, warnings strings.Builder
	err = formatTrace(&out, &warnings, strings.NewReader(`{"s":"a\u001b[2Jb\n\tc"}`+"\nnot json\n"), code)
	if want := "a?[2Jb\n\tc\n{\"n\":1}\n"; err != nil || out.String() != want || !strings.Contains(warnings.String(), "1 unreadable") {
		t.Errorf("got %q, %q, %v; want %q", out.String(), warnings.String(), err, want)
	}
}

// A trace is parsed in batches at the same time, which must not reorder its
// entries or lose count of the bad lines.
func TestParseEntries(t *testing.T) {
	const count = 5000
	padding := strings.Repeat("x", 4*parseBatchBytes/count)
	var trace strings.Builder
	for i := range count {
		_, _ = fmt.Fprintf(&trace, "{\"i\":%d,\"s\":%q}\n", i, padding)
		if i%1000 == 0 {
			trace.WriteString("not json\n\n")
		}
	}
	trace.WriteString(`{"i":`) // still being written, so not counted as bad

	entries, unreadable, err := parseEntries(strings.NewReader(trace.String()))
	if err != nil || unreadable != 5 || len(entries) != count {
		t.Fatalf("got %d entries, %d unreadable, %v; want %d, 5, nil", len(entries), unreadable, err, count)
	}
	for i, e := range entries {
		if got := e.(map[string]any)["i"]; got != float64(i) {
			t.Fatalf("entry %d is %v", i, got)
		}
	}

	if entries, unreadable, err = parseEntries(strings.NewReader("")); entries == nil || len(entries) != 0 || unreadable != 0 || err != nil {
		t.Errorf("empty trace: got %v, %d, %v", entries, unreadable, err)
	}
	broken := errors.New("broken")
	if _, _, err = parseEntries(io.MultiReader(strings.NewReader("{}\n"), iotest.ErrReader(broken))); !errors.Is(err, broken) {
		t.Errorf("read error: got %v", err)
	}
}

func TestMissingFilterKey(t *testing.T) {
	for name, command := range map[string]func([]string, io.Writer, io.Writer) error{"trace": Run, "live": Live} {
		for _, args := range [][]string{{"-k"}, {"--jq-output-filter-key"}, {"abc-1", "-k"}} {
			var stderr strings.Builder
			err := command(args, io.Discard, &stderr)
			if err == nil || err.Error() != missingKey {
				t.Errorf("%s %v: %v", name, args, err)
			}
			if !strings.HasPrefix(stderr.String(), missingKey+"\nUsage: agls "+name) {
				t.Errorf("%s %v printed:\n%s", name, args, stderr.String())
			}
		}
		var stderr strings.Builder
		if err := command([]string{"-o"}, io.Discard, &stderr); err == nil || err.Error() != "flag needs an argument: -o" {
			t.Errorf("%s -o: %v", name, err)
		}
	}
}

// trace -k and jq -o take addons alone, on the default base filter, and unlike
// live, add no turn limit.
func TestDefaultBaseFilter(t *testing.T) {
	recipes := ParseRecipes(TraceRecipes)
	for chain, full := range map[string]string{"l10,fshell": "full_agents,last_10,fmt_shell", "ftext": "full_agents,fmt_text"} {
		want, err := ChainScript(recipes, full)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := JQRecipes([]string{"-o", chain}, &out, io.Discard); err != nil || out.String() != want {
			t.Errorf("jq -o %s isn't %s: %v", chain, full, err)
		}
		flags := flag.NewFlagSet("", flag.ContinueOnError)
		format := traceFormatFlags(flags)
		if err := flags.Parse([]string{"-k", chain}); err != nil {
			t.Fatal(err)
		}
		if code, err := format.compile(TracesFilter, DefaultBase); err != nil || code == nil {
			t.Errorf("-k %s: %v", chain, err)
		}
	}
}

func TestTracesDefaultAndRaw(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	file := `{"type":"user","origin":{"kind":"human"},"message":{"content":"hi"}}` + "\n"
	writeFile(t, filepath.Join(root, "projects", "p", "abc-1.jsonl"), file)
	const conn = "192.0.2.1 50000 192.0.2.2 22"
	text := "\x1b[97;48;5;237m\x1b[K\x1b[1;32muser:\x1b[22;97m hi\x1b[0m\n\n"
	for _, c := range []struct{ args, conn, tty, want string }{
		{"abc-1", "", "", text},
		{"abc-1 -k ftext", "", "", "user: hi\n\n"},
		{"abc-1 -k l1", "", "", `{"role":"user","text":"hi","turn":1}` + "\n"},
		{"abc-1 -r", "", "", file},
		{"--raw --all-hosts=false abc-1", conn, "", file}, // another agls
		{"old --all-hosts=false abc-1", conn, "", file},   // one from before --raw
		{"old abc-1", conn, "", file},                     // and before --all-hosts=false
		{"old abc-1", conn, "/dev/pts/3", text},
		{"old abc-1", "", "", text},
		{"abc-1", conn, "", text}, // no older agls uses the new name
		// a person logged in
		{"old abc-1 -k fshell", conn, "", text},
	} {
		t.Setenv("SSH_CONNECTION", c.conn)
		t.Setenv("SSH_TTY", c.tty)
		var out strings.Builder
		args, old := strings.CutPrefix(c.args, "old ")
		command := Run
		if old {
			command = RunOld
		}
		if err := command(strings.Fields(args), &out, io.Discard); err != nil || out.String() != c.want {
			t.Errorf("%+v: %v, printed %q", c, err, out.String())
		}
	}
	for _, args := range [][]string{{"-r", "-k", "user", "abc-1"}, {"-r", "-o", ".", "abc-1"}} {
		if err := Run(args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "--raw") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// An older agls never asks for an index, so one over SSH isn't taken for its
// request, which gets the whole file.
func TestTracesIndexOverSSHIsFormatted(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "192.0.2.1 50000 192.0.2.2 22")
	t.Setenv("SSH_TTY", "")
	var stderr strings.Builder
	err := RunOld([]string{"0"}, io.Discard, &stderr)
	if err == nil || !strings.Contains(err.Error(), "starts at 1") || stderr.Len() > 0 {
		t.Errorf("err %v, stderr %q", err, stderr.String())
	}
}
