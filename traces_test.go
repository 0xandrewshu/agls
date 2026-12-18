package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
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
	sessions := []Session{
		{SessionID: "a", CWD: "/one", Transcript: "/t/a"},
		{SessionID: "b", CWD: "/two", Transcript: "/t/b"},
		{SessionID: "c", CWD: "/two", Transcript: "/t/c"},
		{CWD: "/one"}, // no transcript yet
	}
	for _, c := range []struct{ id, cwd, want string }{
		{"b", "", "/t/b"},
		{"", "/one", "/t/a"},
		{"", "/two", ""},   // ambiguous
		{"", "/three", ""}, // none
		{"z", "", ""},
	} {
		got, err := runningTrace(sessions, c.id, c.cwd)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("runningTrace(%q, %q) = %q, %v; want %q", c.id, c.cwd, got, err, c.want)
		}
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
		// The two replies are joined with a newline before being cut.
		"short_agents": `{"role":"user","text":"hi","turn":1}` + "\n" +
			`{"role":"agent","text":"` + joined[:100] + `\n  [...]\n  ` + strings.ReplaceAll(joined[len(joined)-100:], "\n", `\n`) + `","turn":1}` + "\n" +
			`{"role":"user","text":"more","turn":2}` + "\n",
		"tool_calls":               `{"input":{"command":"ls"},"name":"Bash","role":"tool","turn":1}` + "\n",
		"user,format_text":         "user: hi\n\nuser: more\n\n",
		"tool_calls,format_text":   `tool: Bash {"command":"ls"}` + "\n",
		"user,format_shell":        "\x1b[97;48;5;237m\x1b[K\x1b[1;32muser:\x1b[22;97m hi\x1b[0m\n\n\x1b[97;48;5;237m\x1b[K\x1b[1;32muser:\x1b[22;97m more\x1b[0m\n\n",
		"tool_calls,format_shell":  "\x1b[1;33mtool:\x1b[0m " + `Bash {"command":"ls"}` + "\n",
		"user,last_10,format_text": "user: hi\n\nuser: more\n\n",
	}
	recipes := parseRecipes(traceRecipes)
	if headings := strings.Count(traceRecipes, "\n## "); len(recipes) != headings {
		t.Fatalf("%d recipes from %d headings", len(recipes), headings)
	}
	for _, r := range recipes {
		if !r.addon && want[r.key] == "" {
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

func runChain(t *testing.T, recipes []recipe, chain, trace string) string {
	t.Helper()
	script, err := chainScript(recipes, chain)
	if err != nil {
		t.Fatalf("%s: %v", chain, err)
	}
	code, err := compileJQ(script)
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
	recipes := parseRecipes(traceRecipes)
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
// any format, even the colors that format_shell itself may use.
func TestConversationCantSendEscapes(t *testing.T) {
	trace := `{"type":"user","origin":{"kind":"human"},"message":{"content":"a\u001b[31mb\u001b]0;t\u0007c\u009b2Jd"}}`
	recipes := parseRecipes(traceRecipes)
	for chain, want := range map[string]string{
		"user":              `"a\u001b[31mb\u001b]0;t\u0007c\u009b2Jd"`,
		"user,format_text":  "a?[31mb?]0;t?c?2Jd",
		"user,format_shell": "a?[31mb?]0;t?c?2Jd",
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
	recipes := parseRecipes(traceRecipes)
	for _, count := range []string{"N", "0", "101", "", "-1", "+5", "05", "5.0", "abc", "99999999999999999999"} {
		for _, name := range []string{"first_", "last_"} {
			if _, err := chainScript(recipes, "user,"+name+count); err == nil || !strings.Contains(err.Error(), "from 1 to 100") {
				t.Errorf("%s%s: %v", name, count, err)
			}
		}
	}
	for chain, want := range map[string]string{
		"last_10":                   "is an addon",
		"user,tool_calls":           "is a base filter",
		"user,format_text,last_10":  "must come last",
		"user,":                     "no filter",
		"user,nope":                 "no filter",
		"user,format_text,nope":     "must come last",
		"user,format_shell,last_10": "must come last",
	} {
		if script, err := chainScript(recipes, chain); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q; script %q", chain, err, want, script)
		}
	}
}

func TestJQRecipesOutput(t *testing.T) {
	run := func(args ...string) (string, error) {
		var out strings.Builder
		err := jqRecipes(args, &out, io.Discard)
		return out.String(), err
	}
	for _, c := range []struct {
		args         []string
		want, absent string
	}{
		{nil, "addon  last_N ", "def text"},
		{[]string{"--output-as-jq", "user"}, "def text", "```"},
		{[]string{"--describe", "user"}, "## \"user\" - ", "\"tool_calls\""},
		{[]string{"-d", "tool_calls"}, "```jq", "# Addons"},
		{[]string{"-o", "user,last_7"}, "\n| 7 as $n\n", "```"},
		{[]string{"-d", "last_7"}, "\n7 as $n\n", "10 as $n"},
		{[]string{"-d", "last_N"}, "## \"last_N\" - ", "first_N"},
		{[]string{"-v"}, "## \"tool_calls\" - ", "KEY  "},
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
		err := traces(append(args, "some-id"), &out, io.Discard)
		if err == nil || strings.Contains(err.Error(), "some-id") || out.Len() > 0 {
			t.Errorf("%q: %v, printed %q", args, err, out.String())
		}
	}
}

func TestFormatTraceOutput(t *testing.T) {
	code, err := compileJQ(`.[0].s, {n: length}`)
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
