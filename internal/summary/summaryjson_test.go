package summary

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"agls/internal/trace"

	"agls/internal/remote"

	"agls/internal/agent"

	"agls/internal/cli"
)

func TestSummaryRecords(t *testing.T) {
	entries := testEntries()
	entries[1].Ai = &AiSummary{N: 2, Doing: "Adding a\ntest"}
	entries[1].SessionID, entries[1].Transcript = "abc-1", "/t/abc-1.jsonl"
	sortSummary(entries)
	records := summaryRecords(entries)
	for i, want := range []string{
		`{"agent":{"host":"local","agent_cli":"claude","status":"idle","pid":0,"elapsed_secs":120,"project_name":"api","git_branch":"main"},` +
			`"session":{"session_id":"abc-1","transcript_path":"/t/abc-1.jsonl","size_bytes":100,"modified_at_ms":1699999880000},"state":"idle","doing":"Adding a test","needs":""}`,
		`{"agent":{"host":"local","agent_cli":"claude","status":"idle","pid":0,"elapsed_secs":120,"project_name":"new","git_branch":"main"},` +
			`"session":{"size_bytes":100,"modified_at_ms":1699999880000},"state":"idle"}`,
		`{"agent":{"host":"local","agent_cli":"claude","status":"busy","pid":0,"elapsed_secs":120,"project_name":"shop","git_branch":"main"},` +
			`"session":{"size_bytes":100,"modified_at_ms":1699999880000},"state":"working","asked":"Fix the ?[2Jcart","said":"Found it."}`,
	} {
		if got, err := json.Marshal(records[i]); err != nil || string(got) != want {
			t.Errorf("%d: got %s, %v\nwant %s", i, got, err, want)
		}
	}
}

func TestTranscriptFiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.jsonl")
	writeFile(t, file, "12345")
	targets := []remote.Target{{Name: "box", Dest: "box"}, {Name: "down", Dest: "down"}, {Name: "unused", Dest: "unused"}}
	lookUp := transcriptFiles([]agent.Session{
		{Host: cli.LocalName, Transcript: file},
		{Host: "box", Transcript: "/r/b.jsonl"},
		{Host: "down", Transcript: "/r/c.jsonl"},
		{Host: "unused"}, // no transcript yet
	}, targets, func(to remote.Target, _ string) ([]byte, error) {
		switch to.Name {
		case "box":
			return []byte(`{"sessions":[{"transcript_path":"/r/b.jsonl","size_bytes":7,"modified_at_ms":9}]}`), nil
		case "unused":
			t.Error("asked a machine for nothing")
		}
		return nil, errors.New("no route")
	})
	for _, c := range []struct {
		host, path string
		want       int64
	}{{cli.LocalName, file, 5}, {"box", "/r/b.jsonl", 7}, {"down", "/r/c.jsonl", 0}, {cli.LocalName, "", 0}} {
		got := lookUp(trace.LiveTrace{Host: c.host, Transcript: c.path})
		if got.size != c.want || (got.modifiedAtMS != 0) != (c.want != 0) {
			t.Errorf("%s %s: %+v, want size %d", c.host, c.path, got, c.want)
		}
	}
}
