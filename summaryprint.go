package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// summaryView is how to print the summary.
type summaryView struct {
	now     time.Time
	idle    []string // machines where no agent is working
	verbose bool
	short   bool // links as short labels that open the URL, for a terminal
	colors  bool
}

func (v summaryView) color(code, text string) string {
	if !v.colors || code == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// ago is how long ago the agent was last active, if that is known.
func (v summaryView) ago(e summaryEntry) (time.Duration, bool) {
	if e.file.modifiedAtMS == 0 {
		return 0, false
	}
	// Another machine's clock can be ahead.
	return max(v.now.Sub(time.UnixMilli(e.file.modifiedAtMS)), 0), true
}

// idleHosts are the machines that answered and have no agent at work.
func idleHosts(statuses []hostStatus, sessions []Session) []string {
	var idle []string
	for _, h := range statuses {
		busy := slices.ContainsFunc(sessions, func(s Session) bool { return s.Host == h.Name && s.Status == "busy" })
		if h.OK && !busy {
			idle = append(idle, h.Name)
		}
	}
	return idle
}

// effort is "quick" or "long". A prompt in the terminal that the model saw
// nothing of is quick.
func (e summaryEntry) effort() string {
	if e.ai != nil && e.ai.Effort == effortLong && len(e.asks()) > 0 {
		return effortLong
	}
	return "quick"
}

const (
	groupQuick   = "QUICK"
	groupLong    = "LONG"
	groupOther   = "NOT SUMMARIZED"
	groupWorking = "WORKING"
	groupJob     = "WAITING ON A JOB"
	groupNothing = "NOTHING NEEDED"
)

// column is the heading of what the group's lines say.
var summaryGroups = []struct{ name, hint, color, column string }{
	{groupQuick, "a few minutes each", "1;38;5;208", "NEEDS"},
	{groupLong, "needs a sitting", "1;38;5;208", "NEEDS"},
	{groupOther, "no summary from the model", "1", "LAST MESSAGE"},
	{groupJob, "will continue by itself", "1;38;5;71", "WAITING FOR"},
	{groupWorking, "", "1;38;5;71", "DOING"},
	{groupNothing, "", "1;38;5;117", "DOING"},
}

func (e summaryEntry) group() string {
	switch state := e.state(); {
	case state == stateWorking:
		return groupWorking
	case state == stateWaiting && e.effort() == effortLong:
		return groupLong
	case state == stateWaiting:
		return groupQuick
	case e.ai == nil:
		return groupOther // its quote may hold a question
	case len(e.jobs) > 0:
		return groupJob
	}
	return groupNothing
}

// printSummary prints a count, then the agents: grouped by what they need if a
// model summarized any, and otherwise each with quotes from its conversation.
func printSummary(w io.Writer, entries []summaryEntry, view summaryView) error {
	var out strings.Builder
	writeSummaryCount(&out, entries, view)
	if slices.ContainsFunc(entries, func(e summaryEntry) bool { return e.ai != nil }) {
		writeGroups(&out, entries, view)
	} else {
		writeQuotes(&out, entries, view)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

func writeSummaryCount(out *strings.Builder, entries []summaryEntry, view summaryView) {
	var states []string
	counts := map[string]int{}
	for _, e := range entries {
		state := e.state()
		if len(e.jobs) > 0 && e.state() != stateWaiting && e.state() != stateWorking {
			state = "ON A JOB"
		}
		if counts[state] == 0 {
			states = append(states, state)
		}
		counts[state]++
	}
	for i, s := range states {
		states[i] = fmt.Sprintf("%d %s", counts[s], dash(strings.ToLower(s)))
	}
	_, _ = fmt.Fprintf(out, "%s: %s", count(len(entries), "agent"), strings.Join(states, ", "))
	if len(view.idle) > 0 {
		names := make([]string, len(view.idle))
		for i, name := range view.idle {
			names[i] = view.color(machineColor, dash(name))
		}
		_, _ = fmt.Fprintf(out, " · nothing working on: %s", strings.Join(names, ", "))
	}
	out.WriteString("\n")
}

func writeQuotes(out *strings.Builder, entries []summaryEntry, view summaryView) {
	home := userHome()
	for _, e := range entries {
		about := []string{
			view.color(folderColor, dash(cmp.Or(e.ProjectName, tablePath(e.CWD, home)))),
			view.color(machineColor, dash(e.Host)),
		}
		if e.GitBranch != "" {
			about = append(about, dash(e.GitBranch))
		}
		about = append(about, dash(e.AgentCLI))
		if ago, known := view.ago(e); known {
			about = append(about, view.color(activeColor(ago), "last active "+uptime(int64(ago.Seconds()))+" ago"))
		}
		heading := view.color(stateColors[e.state()], fmt.Sprintf("%-8s", dash(e.state())))
		_, _ = fmt.Fprintf(out, "\n%s %s\n", heading, strings.Join(about, " · "))
		for _, l := range e.quoteLines() {
			_, _ = fmt.Fprintf(out, "  %-6s %s\n", l[0], l[1])
		}
		writeJobs(out, e.jobs, view.now, "  ", quoteAboutAt)
		view.writeLinks(out, e, "  ", quoteAboutAt)
	}
}

// quoteAboutAt is where a job's description starts without the columns of the groups.
const quoteAboutAt = 49

// nameChars is the widest that a project or machine column gets.
const nameChars = 28

func writeGroups(out *strings.Builder, entries []summaryEntry, view summaryView) {
	home := userHome()
	project := func(e summaryEntry) string {
		return clip(dash(cmp.Or(e.ProjectName, tablePath(e.CWD, home))), nameChars)
	}
	machine := func(e summaryEntry) string { return clip(dash(e.Host), nameChars) }
	const activeHeading = "LAST ACTIVE"
	projectWidth, machineWidth := len("PROJECT"), len("MACHINE")
	for _, e := range entries {
		projectWidth = max(projectWidth, utf8.RuneCountInString(project(e)))
		machineWidth = max(machineWidth, utf8.RuneCountInString(machine(e)))
	}
	// The column of what each line says, which job descriptions line up with: each
	// column before it has 2 spaces around it.
	saysAt := 2 + projectWidth + 2 + machineWidth + 2 + len(activeHeading) + 2
	pad := func(code, text string, width int) string {
		return view.color(code, text) + strings.Repeat(" ", width-utf8.RuneCountInString(text))
	}
	ordered := view.order(entries)

	for _, group := range summaryGroups {
		var in []summaryEntry
		for _, e := range ordered {
			if e.group() == group.name {
				in = append(in, e)
			}
		}
		if len(in) == 0 {
			continue
		}
		heading := view.color(group.color, group.name)
		about := strconv.Itoa(len(in))
		if group.hint != "" {
			about += ", " + group.hint
		}
		heading += " (" + about + ")"
		if group.name == groupNothing && !view.verbose {
			names := make([]string, len(in))
			for i, e := range in {
				names[i] = project(e) + " (" + machine(e) + ")"
			}
			_, _ = fmt.Fprintf(out, "\n%s: %s\n", heading, strings.Join(names, ", "))
			continue
		}
		_, _ = fmt.Fprintf(out, "\n%s\n  %-*s  %-*s  %s  %s\n", heading,
			projectWidth, "PROJECT", machineWidth, "MACHINE", activeHeading, group.column)
		for i, e := range in {
			if i > 0 {
				out.WriteString("\n")
			}
			age, color := "-", ""
			if ago, known := view.ago(e); known {
				age, color = uptime(int64(ago.Seconds())), activeColor(ago)
			}
			_, _ = fmt.Fprintf(out, "  %s  %s  %s  %s\n", pad(folderColor, project(e), projectWidth),
				pad(machineColor, machine(e), machineWidth), pad(color, age, len(activeHeading)), e.headline(view.now))
			if view.verbose {
				writeDetails(out, e)
			}
			writeJobs(out, e.jobs, view.now, "      ", saysAt)
			view.writeLinks(out, e, "      ", saysAt)
		}
	}
}

// order is that of the agents within each group: those on idle machines first,
// then those that have waited longest.
func (v summaryView) order(entries []summaryEntry) []summaryEntry {
	ordered := slices.Clone(entries)
	slices.SortStableFunc(ordered, func(a, b summaryEntry) int {
		rank := func(e summaryEntry) int {
			if slices.Contains(v.idle, e.Host) {
				return 0
			}
			return 1
		}
		aAgo, _ := v.ago(a)
		bAgo, _ := v.ago(b)
		return cmp.Or(rank(a)-rank(b), cmp.Compare(bAgo, aAgo))
	})
	return ordered
}

// headline is what an agent's one line says.
func (e summaryEntry) headline(now time.Time) string {
	asks := e.asks()
	switch {
	case e.group() == groupJob:
		return jobsText(e.jobs, now)
	case e.state() != stateWaiting && e.ai != nil:
		return clip(oneLine(e.ai.Doing), summaryChars)
	case len(asks) > 1:
		return fmt.Sprintf("%s (+%d more)", asks[0], len(asks)-1)
	case len(asks) == 1:
		return asks[0]
	case e.state() == stateWaiting:
		return "Answer: a prompt in its terminal"
	}
	asked, said := e.quotes()
	return cmp.Or(said, asked, oneLine(e.Error), "no messages yet")
}

// writeDetails prints what --verbose adds below an agent's line.
func writeDetails(out *strings.Builder, e summaryEntry) {
	about := dash(e.AgentCLI)
	if e.GitBranch != "" {
		about = dash(e.GitBranch) + " · " + about
	}
	_, _ = fmt.Fprintf(out, "      %-7s  %s\n", "on", about)
	if e.state() != stateWaiting && e.group() != groupJob {
		return // the line already says what it's doing
	}
	if e.ai != nil {
		_, _ = fmt.Fprintf(out, "      %-7s  %s\n", "doing", clip(oneLine(e.ai.Doing), summaryChars))
	}
	for i, ask := range e.asks() {
		if i > 0 {
			_, _ = fmt.Fprintf(out, "      %-7s  %s\n", "also", ask)
		}
	}
}

// writeLinks prints a line for each link: the URL in full, or with short a label
// that the terminal opens it from (an OSC 8 hyperlink), and after it what the
// model says the link is for, from the column aboutAt if the label leaves room.
func (v summaryView) writeLinks(out *strings.Builder, e summaryEntry, indent string, aboutAt int) {
	for _, l := range e.links {
		kind, text := l.Kind, l.URL
		if kind == linkPR {
			kind = "PR"
		}
		if v.short {
			label := l.label()
			// The URL is only the characters that links.go lets through.
			text = "\x1b]8;;" + l.URL + "\x1b\\" + v.color("4", label) + "\x1b]8;;\x1b\\"
			if about := e.linkAbouts[l.URL].text(l.Kind); about != "" {
				// 9 is the width of the kind and the space after it.
				text += strings.Repeat(" ", max(aboutAt-len(indent)-9-utf8.RuneCountInString(label), 2)) + about
			}
		}
		_, _ = fmt.Fprintf(out, "%s%-7s  %s\n", indent, kind, text)
	}
}
