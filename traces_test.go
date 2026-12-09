package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

// The `jq` blocks in docs/trace-recipes.md, which `agls jq-recipes` prints, must
// give the same result for both agents' formats.
func TestTraceRecipes(t *testing.T) {
	doc, err := os.ReadFile("docs/trace-recipes.md")
	if err != nil {
		t.Fatal(err)
	}
	var recipes []string
	for _, block := range strings.Split(string(doc), "```jq\n")[1:] {
		recipe, _, _ := strings.Cut(block, "```")
		recipes = append(recipes, recipe)
	}
	if len(recipes) != 3 {
		t.Fatalf("%d recipes in the doc, want 3", len(recipes))
	}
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
	want := []string{
		"user: hi\n\nagent: " + long[:150] + "\n\nagent: " + long[150:] + "\n\nuser: more\n\n",
		// The two replies are joined with a newline before being cut.
		"user: hi\nagent: " + joined[:100] + "\n  [...]\n  " + joined[len(joined)-100:] + "\n\nuser: more\n\n",
		`Bash {"command":"ls"}` + "\n",
	}
	for name, trace := range map[string]string{"claude": claude, "codex": codex} {
		for i, recipe := range recipes {
			code, err := compileJQ(recipe)
			if err != nil {
				t.Fatalf("recipe %d: %v", i+1, err)
			}
			var out, warnings strings.Builder
			if err := formatTrace(&out, &warnings, strings.NewReader(trace), code); err != nil {
				t.Fatalf("%s, recipe %d: %v", name, i+1, err)
			}
			if out.String() != want[i] || warnings.Len() > 0 {
				t.Errorf("%s, recipe %d:\n%q\nwant\n%q\nwarnings: %s", name, i+1, out.String(), want[i], &warnings)
			}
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
