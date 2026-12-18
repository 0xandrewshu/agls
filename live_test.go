package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadTraces(t *testing.T) {
	script, err := chainScript(parseRecipes(traceRecipes), liveFilter)
	if err != nil {
		t.Fatal(err)
	}
	format, err := compileJQ(script)
	if err != nil {
		t.Fatal(err)
	}
	sessions := []Session{
		{SessionID: "ok", Transcript: "/t", Host: "box", Command: "claude --secret"},
		{SessionID: "down", Transcript: "/t"},
		{AgentCLI: "codex"}, // no message yet
	}
	got := readTraces(sessions, format, func(s Session) (io.Reader, error) {
		if s.SessionID == "down" {
			return nil, errors.New("connection refused")
		}
		return strings.NewReader(`{"type":"user","origin":{"kind":"human"},"message":{"content":"hi <b>"}}` + "\n"), nil
	})
	if len(got) != 3 || len(got[0].Trace) != 1 || string(got[0].Trace[0]) != `{"role":"user","text":"hi <b>","turn":1}` || got[0].Error != "" {
		t.Fatalf("got %+v", got)
	}
	if got[1].Error != "connection refused" || !strings.Contains(got[2].Error, "no transcript") {
		t.Errorf("errors: %q, %q", got[1].Error, got[2].Error)
	}
	var doc bytes.Buffer
	if err := writeJSON(&doc, got); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc.String(), "--secret") || strings.Contains(doc.String(), `"trace": null`) {
		t.Errorf("document has a command line or a null trace:\n%s", &doc)
	}
}

func TestWithIDs(t *testing.T) {
	sessions := func() []Session { return []Session{{SessionID: "a"}, {}, {SessionID: "b"}} }
	if got, err := withIDs(sessions(), nil); err != nil || len(got) != 3 {
		t.Errorf("no IDs: %+v, %v", got, err)
	}
	if got, err := withIDs(sessions(), []string{"b"}); err != nil || len(got) != 1 || got[0].SessionID != "b" {
		t.Errorf("b: %+v, %v", got, err)
	}
	for _, ids := range [][]string{{"a", "gone"}, {""}} {
		if _, err := withIDs(sessions(), ids); err == nil {
			t.Errorf("%q: no error", ids)
		}
	}
}
