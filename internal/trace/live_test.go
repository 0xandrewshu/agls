package trace

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"agls/internal/agent"

	"agls/internal/cli"
)

func TestReadTraces(t *testing.T) {
	script, err := ChainScript(ParseRecipes(TraceRecipes), LiveFilter)
	if err != nil {
		t.Fatal(err)
	}
	format, err := cli.CompileJQ(script)
	if err != nil {
		t.Fatal(err)
	}
	sessions := []agent.Session{
		{SessionID: "ok", Transcript: "/t", Host: "box", Command: "claude --secret"},
		{SessionID: "down", Transcript: "/t"},
		{AgentCLI: "codex"}, // no message yet
	}
	got := ReadTraces(sessions, format, func(s agent.Session) (io.Reader, error) {
		if s.SessionID == "down" {
			return nil, errors.New("connection refused")
		}
		return strings.NewReader(`{"type":"user","origin":{"kind":"human"},"message":{"content":"hi <b>"}}` + "\n"), nil
	}, func(int, LiveTrace) {})
	if len(got) != 3 || len(got[0].Trace) != 1 || string(got[0].Trace[0]) != `{"role":"user","text":"hi <b>","turn":1}` || got[0].Error != "" {
		t.Fatalf("got %+v", got)
	}
	if got[1].Error != "connection refused" || !strings.Contains(got[2].Error, "no transcript") {
		t.Errorf("errors: %q, %q", got[1].Error, got[2].Error)
	}
	var doc bytes.Buffer
	if err := cli.WriteJSON(&doc, got); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc.String(), "--secret") || strings.Contains(doc.String(), `"trace": null`) {
		t.Errorf("document has a command line or a null trace:\n%s", &doc)
	}
}

func TestLiveTakesNoArguments(t *testing.T) {
	err := Live([]string{"abc-1"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Errorf("err = %v", err)
	}
}

func TestFillChain(t *testing.T) {
	recipes := ParseRecipes(TraceRecipes)
	for chain, want := range map[string]string{
		"last_20":             "full_agents,last_20",
		"first_3,fmt_text":    "full_agents,first_3,fmt_text",
		"user":                "user",
		"user,fmt_text":       "user,fmt_text",
		"fmt_text":            "full_agents,last_10,fmt_text",
		"full_agents":         "full_agents",
		"raw,last_20":         "raw,last_20",
		"l20":                 "full_agents,l20",
		"fshell":              "full_agents,last_10,fshell",
		"full,l3":             "full,l3",
		"user,first_9,last_2": "user,first_9,last_2",
	} {
		got := fillChain(recipes, chain, LiveFilter)
		if got != want {
			t.Errorf("%s: got %s, want %s", chain, got, want)
		}
		if _, err := ChainScript(recipes, got); err != nil {
			t.Errorf("%s: %v", got, err)
		}
	}
	// Mistakes are still errors, not replaced by the defaults.
	for _, chain := range []string{"", "nope", "last_0", "last_N", "last_20,user", "user,raw"} {
		if _, err := ChainScript(recipes, fillChain(recipes, chain, LiveFilter)); err == nil {
			t.Errorf("%q: no error", chain)
		}
	}
}
