package summary

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agls/internal/agent"

	"agls/internal/cli"
)

const (
	// jobsBase is the base filter for summary: the conversation and the jobs.
	jobsBase = "full_jobs"
	roleJob  = "job"
)

const (
	jobCommand = "bg"
	jobMonitor = "monitor"
	jobCron    = "cron"
	jobWakeup  = "wakeup"
	jobAgent   = "agent"
)

type jobName struct{ kind, name string }

var jobNames = []jobName{
	{jobCommand, "background command"},
	{jobMonitor, "monitor"},
	{jobAgent, "background agent"},
	{jobCron, "cron job"},
	{jobWakeup, "wakeup"},
}

// jobEvent is a job record of the full_jobs filter: a start or an end. Claude Code
// writes some times with a fraction, which an integer field wouldn't take.
type jobEvent struct {
	Event     string  `json:"event"`
	Kind      string  `json:"kind"`
	ID        string  `json:"id"`
	At        string  `json:"at"`
	TimeoutMS float64 `json:"timeout_ms"`
	NextMS    float64 `json:"next_ms"`
	MaxAgeMS  float64 `json:"max_age_ms"`
	Schedule  string  `json:"schedule"`
	Recurring bool    `json:"recurring"`
	Durable   bool    `json:"durable"`
	// Call links a start to the call record, which has About or Prompt.
	Call   string `json:"call"`
	About  string `json:"about"`
	Prompt string `json:"prompt"`
}

// job is one that an agent waits on. Doubtful ones may have died unnoticed.
type job struct {
	Kind     string `json:"kind"`
	SinceMS  int64  `json:"since_ms,omitempty"`
	Schedule string `json:"schedule,omitempty"`
	NextMS   int64  `json:"next_ms,omitempty"`
	// About is what the job does: Claude Code's description, or for a cron job or
	// wakeup, the model's few words on its prompt.
	About    string `json:"about,omitempty"`
	Doubtful bool   `json:"doubtful,omitempty"`

	prompt string // for the model only; never printed
}

// jobChars is how much of a job's description is shown.
const jobChars = 80

// jobPrompt is a prompt for the model to put in a few words. J is its place among
// the agent's, from 1.
type jobPrompt struct {
	J      int    `json:"j"`
	Prompt string `json:"prompt"`
}

// jobAbout is what the model says one of those prompts does.
type jobAbout struct {
	J     int    `json:"j"`
	About string `json:"about"`
}

func jobPrompts(jobs []job) []jobPrompt {
	var prompts []jobPrompt
	for _, j := range jobs {
		if j.prompt != "" {
			prompts = append(prompts, jobPrompt{len(prompts) + 1, j.prompt})
		}
	}
	return prompts
}

// describeJobs puts the model's words on the jobs that have a prompt.
func describeJobs(entries []Entry) {
	for _, e := range entries {
		if e.Ai == nil {
			continue
		}
		n := 0
		for i := range e.Jobs {
			if e.Jobs[i].prompt == "" {
				continue
			}
			n++
			for _, a := range e.Ai.Jobs {
				if a.J == n && OneLine(a.About) != "" {
					e.Jobs[i].About = Clip(OneLine(a.About), jobChars)
				}
			}
		}
	}
}

// Summary is what a job is and when, such as "background command, 2h ago".
func (j job) Summary(now time.Time) string {
	name := j.Kind
	for _, k := range jobNames {
		if k.kind == j.Kind {
			name = k.name
		}
	}
	when := ""
	switch {
	case j.Schedule != "":
		when = ", " + Clip(strings.ToLower(j.Schedule), jobChars)
	case j.NextMS > 0:
		when = ", in " + cli.Uptime(int64(max(time.UnixMilli(j.NextMS).Sub(now), 0).Seconds()))
	case j.SinceMS > 0:
		when = ", " + cli.Uptime(int64(max(now.Sub(time.UnixMilli(j.SinceMS)), 0).Seconds())) + " ago"
	}
	return name + when
}

// writeJobs prints a line for each job: what it is, when, and what it does, which
// starts at the column aboutAt if what comes before leaves room.
func writeJobs(out *strings.Builder, jobs []job, now time.Time, indent string, aboutAt int) {
	for _, j := range jobs {
		line := j.Summary(now)
		if j.About != "" {
			// 9 is the width of the "job" label and the space after it.
			gap := max(aboutAt-len(indent)-9-utf8.RuneCountInString(line), 2)
			line += strings.Repeat(" ", gap) + j.About
		}
		if j.Doubtful {
			line += " · may be dead: no child process"
		}
		_, _ = fmt.Fprintf(out, "%s%-7s  %s\n", indent, "job", line)
	}
}

// startSlack allows for the rounding of a process's start.
const startSlack = time.Minute

// pendingJobs are those started and not ended, that can still be running in an
// agent whose process started at startedMS, 0 if unknown, and has that many
// child processes. Only the kinds in jobNames count: a kind is printed, and the
// records can come from another machine.
func pendingJobs(events []jobEvent, startedMS int64, children int, now time.Time) []job {
	var pending []jobEvent
	calls := map[string]jobEvent{}
	for _, e := range events {
		if e.Event == "call" {
			calls[e.Call] = e
			continue
		}
		pending = slices.DeleteFunc(pending, func(p jobEvent) bool { return p.ID == e.ID })
		if e.Event == "start" && e.ID != "" && slices.ContainsFunc(jobNames, func(n jobName) bool { return n.kind == e.Kind }) {
			pending = append(pending, e)
		}
	}
	var jobs []job
	for _, e := range pending {
		at, err := time.Parse(time.RFC3339, e.At)
		var since int64
		if err == nil {
			since = at.UnixMilli()
		}
		past := func(ms float64) bool { return ms < float64(now.UnixMilli()) }
		switch {
		// A job ends with its process, but a durable cron job comes back.
		case err == nil && startedMS > 0 && !e.Durable && at.Before(time.UnixMilli(startedMS).Add(-startSlack)),
			e.Kind == jobMonitor && e.TimeoutMS > 0 && since > 0 && past(float64(since)+e.TimeoutMS),
			e.Kind == jobCron && !e.Recurring && e.NextMS > 0 && past(e.NextMS),
			e.Kind == jobCron && e.Recurring && e.MaxAgeMS > 0 && since > 0 && past(float64(since)+e.MaxAgeMS),
			e.Kind == jobWakeup && past(e.NextMS):
			continue
		}
		call := calls[e.Call]
		j := job{Kind: e.Kind, SinceMS: since, Schedule: OneLine(e.Schedule), About: Clip(OneLine(call.About), jobChars), prompt: call.Prompt}
		if e.Kind == jobWakeup || e.Kind == jobCron && !e.Recurring {
			j.NextMS = int64(e.NextMS)
		}
		j.Doubtful = children == 0 && (e.Kind == jobCommand || e.Kind == jobMonitor)
		jobs = append(jobs, j)
	}
	return jobs
}

// jobsText is such as "2 background commands (2h10m), 1 cron job (every hour)",
// with how long ago the oldest of each kind started, or a cron job's schedule.
func jobsText(jobs []job, now time.Time) string {
	var parts []string
	doubtful := false
	for _, kind := range jobNames {
		n, oldest, next := 0, int64(0), int64(0)
		var schedules []string
		for _, j := range jobs {
			if j.Kind != kind.kind {
				continue
			}
			n++
			doubtful = doubtful || j.Doubtful
			if j.SinceMS > 0 && (oldest == 0 || j.SinceMS < oldest) {
				oldest = j.SinceMS
			}
			if j.NextMS > 0 && (next == 0 || j.NextMS < next) {
				next = j.NextMS
			}
			if s := strings.ToLower(j.Schedule); s != "" && !slices.Contains(schedules, s) {
				schedules = append(schedules, s)
			}
		}
		if n == 0 {
			continue
		}
		part := Count(n, kind.name)
		switch {
		case len(schedules) > 0:
			part += fmt.Sprintf(" (%s)", Clip(strings.Join(schedules, "; "), summaryChars))
		case next > 0:
			part += fmt.Sprintf(" (in %s)", cli.Uptime(int64(max(time.UnixMilli(next).Sub(now), 0).Seconds())))
		case oldest > 0:
			part += fmt.Sprintf(" (%s)", cli.Uptime(int64(max(now.Sub(time.UnixMilli(oldest)), 0).Seconds())))
		}
		parts = append(parts, part)
	}
	text := strings.Join(parts, ", ")
	if doubtful {
		text += " · may be dead: no child process"
	}
	return text
}

// withoutJobs leaves out the machines that have an agent with a job still running.
func withoutJobs(idle []string, entries []Entry) []string {
	return slices.DeleteFunc(idle, func(host string) bool {
		return slices.ContainsFunc(entries, func(e Entry) bool {
			return e.Host == host && slices.ContainsFunc(e.Jobs, func(j job) bool { return !j.Doubtful })
		})
	})
}

// jobsReader reads with an agls's full_jobs filter, or if that agls doesn't have
// it yet, with older, which leaves its jobs unknown.
func jobsReader(read, older func(agent.Session) (io.Reader, error)) func(agent.Session) (io.Reader, error) {
	return func(s agent.Session) (io.Reader, error) {
		data, err := read(s)
		if err != nil && strings.Contains(err.Error(), `no filter "`+jobsBase+`"`) {
			return older(s)
		}
		return data, err
	}
}
