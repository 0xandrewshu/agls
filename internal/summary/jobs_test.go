package summary

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"agls/internal/trace"

	"agls/internal/agent"
)

// The transcript's records give job events, without any command or prompt.
func TestJobsFromTranscript(t *testing.T) {
	format, err := ConversationFormat()
	if err != nil {
		t.Fatal(err)
	}
	at := testNow.Add(-time.Hour).UTC().Format(time.RFC3339)
	result := func(r string) string { return `{"type":"user","timestamp":"` + at + `","toolUseResult":` + r + `}` }
	transcript := strings.Join([]string{
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"go"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":` +
			`{"run_in_background":true,"description":"Watch the queue","command":"secret words"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t4","name":"CronCreate","input":{"prompt":"check the queue"}}]}}`,
		`{"type":"user","timestamp":"` + at + `","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]},` +
			`"toolUseResult":{"backgroundTaskId":"b1","stdout":"secret words"}}`,
		result(`{"backgroundTaskId":"b2"}`),
		result(`{"backgroundTaskId":"b3"}`),
		result(`{"taskId":"m1","timeoutMs":1000,"persistent":false}`),
		result(`{"taskId":"m2","timeoutMs":1000,"persistent":true}`),
		`{"type":"user","timestamp":"` + at + `","message":{"content":[{"type":"tool_result","tool_use_id":"t4"}]},` +
			`"toolUseResult":{"id":"c1","humanSchedule":"Every 30 minutes","recurring":true,"durable":false}}`,
		result(`{"id":"c2","humanSchedule":"Once","recurring":false,"nextFireAt":1}`),
		result(`{"id":"c3","humanSchedule":"Every hour","recurring":true}`),
		result(`{"id":"c3"}`),
		// A time with a fraction, as Claude Code writes it.
		result(`{"id":"c4","humanSchedule":"Every hour","recurring":true,"nextFireAt":1797532080531.928,"maxAgeMs":2592000000}`),
		result(`{"task_id":"b2","task_type":"local_bash","command":"secret words"}`),
		`{"type":"queue-operation","content":"<task-notification><task-id>b3</task-id><status>completed</status>"}`,
		// Neither a tool's output nor a monitor's event ends a job.
		result(`{"stdout":"<task-notification><task-id>b1</task-id><status>completed</status>"}`),
		`{"type":"queue-operation","content":"<task-notification><task-id>m2</task-id><event>line</event>"}`,
	}, "\n") + "\n"
	traces := trace.ReadTraces([]agent.Session{{SessionID: "a", Transcript: "/t"}}, format,
		func(agent.Session) (io.Reader, error) { return strings.NewReader(transcript), nil }, func(int, trace.LiveTrace) {})
	entries := Entries(traces)
	if len(entries[0].Messages) != 1 {
		t.Errorf("messages: %+v", entries[0].Messages)
	}
	for _, record := range traces[0].Trace {
		if bytes.Contains(record, []byte("secret")) {
			t.Errorf("record: %s", record)
		}
	}
	started := testNow.Add(-2 * time.Hour).UnixMilli()
	jobs := pendingJobs(entries[0].events, started, 1, testNow)
	got, _ := json.Marshal(jobs)
	since := testNow.Add(-time.Hour).Truncate(time.Second).UnixMilli()
	want, _ := json.Marshal([]job{
		{Kind: jobCommand, SinceMS: since, About: "Watch the queue"},
		{Kind: jobMonitor, SinceMS: since},
		{Kind: jobCron, SinceMS: since, Schedule: "Every 30 minutes"},
		{Kind: jobCron, SinceMS: since, Schedule: "Every hour"},
	})
	if string(got) != string(want) {
		t.Errorf("got %s\nwant %s", got, want)
	}
	if text := jobsText(jobs, testNow); text != "1 background command (1h00m), 1 monitor (1h00m), 2 cron jobs (every 30 minutes; every hour)" {
		t.Error(text)
	}
	// Without a child process, the command and monitor may be gone.
	if text := jobsText(pendingJobs(entries[0].events, started, 0, testNow), testNow); !strings.HasSuffix(text, "may be dead: no child process") {
		t.Error(text)
	}
	// They ended with an earlier process.
	if jobs := pendingJobs(entries[0].events, testNow.Add(-time.Minute).UnixMilli(), 1, testNow); jobs != nil {
		t.Errorf("after a restart: %+v", jobs)
	}
}

func TestSummaryJobs(t *testing.T) {
	entry := func(project, host string, doubtful bool, ai AiSummary) Entry {
		return Entry{
			LiveTrace: trace.LiveTrace{Host: host, ProjectName: project, Status: "idle"}, Ai: &ai,
			Jobs: []job{{Kind: jobCommand, Doubtful: doubtful}},
		}
	}
	entries := []Entry{
		entry("a", "one", false, AiSummary{Doing: "d"}),
		entry("b", "two", true, AiSummary{Doing: "d"}),
		entry("c", "two", true, AiSummary{Doing: "d", Asks: []AiAsk{{"run", "it"}}}),
	}
	idle := withoutJobs([]string{"one", "two"}, entries)
	if !slices.Equal(idle, []string{"two"}) {
		t.Errorf("idle: %v", idle)
	}
	var out bytes.Buffer
	if err := printSummary(&out, entries, View{Now: testNow, Idle: idle}); err != nil {
		t.Fatal(err)
	}
	const want = `3 agents: 2 on a job, 1 waiting · nothing working on: two

QUICK (1, a few minutes each)
  PROJECT  MACHINE  LAST ACTIVE  NEEDS
  c        two      -            Run: it
      job      background command · may be dead: no child process

WAITING ON A JOB (2, will continue by itself)
  PROJECT  MACHINE  LAST ACTIVE  WAITING FOR
  b        two      -            1 background command · may be dead: no child process
      job      background command · may be dead: no child process

  a        one      -            1 background command
      job      background command
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", &out, want)
	}
}

func TestJobsReader(t *testing.T) {
	older := func(agent.Session) (io.Reader, error) { return strings.NewReader("older"), nil }
	for problem, fallsBack := range map[string]bool{`box: no filter "full_jobs"; the keys are: user`: true, "box: no route": false} {
		read := jobsReader(func(agent.Session) (io.Reader, error) { return nil, errors.New(problem) }, older)
		if _, err := read(agent.Session{}); (err == nil) != fallsBack {
			t.Errorf("%s: %v", problem, err)
		}
	}
}

// The model sees a cron job's prompt, and its words are shown, never the prompt.
func TestDescribeJobs(t *testing.T) {
	entries := testEntries()[:1]
	entries[0].Jobs = []job{
		{Kind: jobCommand, About: "Wait for checks", SinceMS: testNow.Add(-time.Minute).UnixMilli()},
		{Kind: jobCron, Schedule: "Every hour", prompt: "private prompt"},
		{Kind: jobCron, Schedule: "Daily", prompt: "another", Doubtful: true},
	}
	if input := newAgentInput(1, entries[0]); !slices.Equal(input.Jobs, []jobPrompt{{1, "private prompt"}, {2, "another"}}) {
		t.Errorf("input: %+v", input.Jobs)
	}
	entries[0].Ai = &AiSummary{Jobs: []jobAbout{{2, "Check the\nqueue"}, {9, "none"}}}
	describeJobs(entries)
	var out strings.Builder
	writeJobs(&out, entries[0].Jobs, testNow, "", 45)
	// The descriptions start at column 45.
	const want = "job      background command, 1m ago          Wait for checks\n" +
		"job      cron job, every hour\n" +
		"job      cron job, daily                     Check the queue · may be dead: no child process\n"
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", &out, want)
	}
}

// A job's description starts in the column of the lines above it.
func TestJobsLineUp(t *testing.T) {
	entries := []Entry{{
		LiveTrace: trace.LiveTrace{Host: "a-long-machine-name", ProjectName: "a-long-project-name", Status: "idle"},
		Ai:        &AiSummary{Doing: "d", Asks: []AiAsk{{"run", "it"}}},
		Jobs:      []job{{Kind: jobCron, Schedule: "Every hour", About: "Check"}},
	}}
	var out strings.Builder
	if err := printSummary(&out, entries, View{Now: testNow}); err != nil {
		t.Fatal(err)
	}
	columns := map[string]int{}
	for _, line := range strings.Split(out.String(), "\n") {
		for _, word := range []string{"NEEDS", "Run: it", "Check"} {
			if i := strings.Index(line, word); i >= 0 {
				columns[word] = i
			}
		}
	}
	if columns["NEEDS"] == 0 || columns["Run: it"] != columns["NEEDS"] || columns["Check"] != columns["NEEDS"] {
		t.Errorf("columns %v in:\n%s", columns, out.String())
	}
}

func TestPendingJobsEdges(t *testing.T) {
	events := []jobEvent{
		{Event: "start", Kind: jobCron, ID: "once"}, // no time for its run
		{Event: "start", Kind: "\x1b]0;x", ID: "odd"},
	}
	if jobs := pendingJobs(events, 0, 1, testNow); len(jobs) != 1 || jobs[0].Kind != jobCron {
		t.Errorf("jobs: %+v", jobs)
	}
	e := Entry{LiveTrace: trace.LiveTrace{Status: "idle"}, Jobs: []job{{Kind: jobCron}}}
	if e.Group() != groupOther {
		t.Errorf("without a summary: %s", e.Group())
	}
}
