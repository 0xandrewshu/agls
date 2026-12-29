package summary

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agls/internal/remote"

	"agls/internal/agent"

	"agls/internal/cli"
)

// View is how to print the summary.
type View struct {
	Now     time.Time
	Idle    []string // machines where no agent is working
	verbose bool
	short   bool // links as short labels that open the URL, for a terminal
	Colors  bool
}

func (v View) Color(code, text string) string {
	if !v.Colors || code == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// Ago is how long ago the agent was last active, if that is known.
func (v View) Ago(e Entry) (time.Duration, bool) {
	if e.file.modifiedAtMS == 0 {
		return 0, false
	}
	// Another machine's clock can be ahead.
	return max(v.Now.Sub(time.UnixMilli(e.file.modifiedAtMS)), 0), true
}

// idleHosts are the machines that answered and have no agent at work.
func idleHosts(statuses []remote.HostStatus, sessions []agent.Session) []string {
	var idle []string
	for _, h := range statuses {
		busy := slices.ContainsFunc(sessions, func(s agent.Session) bool { return s.Host == h.Name && s.Status == "busy" })
		if h.OK && !busy {
			idle = append(idle, h.Name)
		}
	}
	return idle
}

// effort is "quick" or "long". A prompt in the terminal that the model saw
// nothing of is quick.
func (e Entry) effort() string {
	if e.Ai != nil && e.Ai.Effort == effortLong && len(e.Asks()) > 0 {
		return effortLong
	}
	return "quick"
}

const (
	GroupQuick   = "QUICK"
	groupLong    = "LONG"
	groupOther   = "NOT SUMMARIZED" // and nothing says why, or its conversation can't be read
	GroupWorking = "WORKING"
	GroupJob     = "WAITING ON A JOB"
	// groupNew is agents that haven't had a message yet, so there is nothing to summarize.
	groupNew     = "NO MESSAGES YET"
	GroupNothing = "NOTHING NEEDED"
	// GroupBackground is every background session, whatever it needs.
	GroupBackground = "BACKGROUND"
)

// column is the heading of what the group's lines say.
var Groups = []struct{ Name, Hint, Color, column string }{
	{GroupQuick, "a few minutes each", "1;38;5;208", "NEEDS"},
	{groupLong, "needs a sitting", "1;38;5;208", "NEEDS"},
	{groupOther, "no summary from the model", "1", "LAST MESSAGE"},
	{GroupJob, "will continue by itself", "1;38;5;71", "WAITING FOR"},
	{GroupWorking, "", "1;38;5;71", "DOING"},
	{groupNew, "", "1;38;5;117", "DOING"},
	{GroupNothing, "", "1;38;5;117", "DOING"},
	{GroupBackground, "", "1;38;5;245", "DOING"},
}

// noMessages reports whether an agent hasn't had a message yet, and not just that
// none could be read. The agents write a transcript from the first message on, so
// a known session without one has had none.
func (e Entry) noMessages() bool {
	return e.Ai == nil && len(e.Messages) == 0 && e.SessionID != "" && (e.Error == "" || e.Transcript == "")
}

func (e Entry) Group() string {
	switch state := e.State(); {
	case e.Background:
		return GroupBackground
	case state == StateWorking:
		return GroupWorking
	case state == StateWaiting && e.effort() == effortLong:
		return groupLong
	case state == StateWaiting:
		return GroupQuick
	case e.noMessages():
		return groupNew
	case e.Ai == nil:
		return groupOther // its quote may hold a question
	case len(e.Jobs) > 0:
		return GroupJob
	}
	return GroupNothing
}

// printSummary prints a count, then the agents: grouped by what they need if a
// model summarized any, and otherwise each with quotes from its conversation.
func printSummary(w io.Writer, entries []Entry, view View) error {
	var out strings.Builder
	writeSummaryCount(&out, entries, view)
	if slices.ContainsFunc(entries, func(e Entry) bool { return e.Ai != nil }) {
		writeGroups(&out, entries, view)
	} else {
		writeQuotes(&out, entries, view)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

func writeSummaryCount(out *strings.Builder, entries []Entry, view View) {
	var states []string
	counts := map[string]int{}
	for _, e := range entries {
		state := e.State()
		if len(e.Jobs) > 0 && e.State() != StateWaiting && e.State() != StateWorking {
			state = "ON A JOB"
		}
		if counts[state] == 0 {
			states = append(states, state)
		}
		counts[state]++
	}
	for i, s := range states {
		states[i] = fmt.Sprintf("%d %s", counts[s], cli.Dash(strings.ToLower(s)))
	}
	_, _ = fmt.Fprintf(out, "%s: %s", Count(len(entries), "agent"), strings.Join(states, ", "))
	if len(view.Idle) > 0 {
		names := make([]string, len(view.Idle))
		for i, name := range view.Idle {
			names[i] = view.Color(MachineColor, cli.Dash(name))
		}
		_, _ = fmt.Fprintf(out, " · nothing working on: %s", strings.Join(names, ", "))
	}
	out.WriteString("\n")
}

func writeQuotes(out *strings.Builder, entries []Entry, view View) {
	home := cli.UserHome()
	for _, e := range entries {
		about := []string{
			view.Color(FolderColor, cli.Dash(cmp.Or(e.ProjectName, cli.TablePath(e.CWD, home)))),
			view.Color(MachineColor, cli.Dash(e.Host)),
		}
		if e.GitBranch != "" {
			about = append(about, cli.Dash(e.GitBranch))
		}
		about = append(about, cli.Dash(e.AgentCLI))
		if ago, known := view.Ago(e); known {
			about = append(about, view.Color(ActiveColor(ago), "last active "+cli.Uptime(int64(ago.Seconds()))+" ago"))
		}
		heading := view.Color(stateColors[e.State()], fmt.Sprintf("%-8s", cli.Dash(e.State())))
		_, _ = fmt.Fprintf(out, "\n%s %s\n", heading, strings.Join(about, " · "))
		for _, l := range e.quoteLines() {
			_, _ = fmt.Fprintf(out, "  %-6s %s\n", l[0], l[1])
		}
		writeJobs(out, e.Jobs, view.Now, "  ", quoteAboutAt)
		view.writeLinks(out, e, "  ", quoteAboutAt)
	}
}

// quoteAboutAt is where a job's description starts without the columns of the groups.
const quoteAboutAt = 49

// NameChars is the widest that a project or machine column gets.
const NameChars = 28

func writeGroups(out *strings.Builder, entries []Entry, view View) {
	home := cli.UserHome()
	project := func(e Entry) string {
		return Clip(cli.Dash(cmp.Or(e.ProjectName, cli.TablePath(e.CWD, home))), NameChars)
	}
	machine := func(e Entry) string { return Clip(cli.Dash(e.Host), NameChars) }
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
		return view.Color(code, text) + strings.Repeat(" ", width-utf8.RuneCountInString(text))
	}
	ordered := view.Order(entries)

	for _, group := range Groups {
		var in []Entry
		for _, e := range ordered {
			if e.Group() == group.Name {
				in = append(in, e)
			}
		}
		if len(in) == 0 {
			continue
		}
		heading := view.Color(group.Color, group.Name)
		about := strconv.Itoa(len(in))
		if group.Hint != "" {
			about += ", " + group.Hint
		}
		heading += " (" + about + ")"
		if slices.Contains([]string{groupNew, GroupNothing, GroupBackground}, group.Name) && !view.verbose {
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
			if ago, known := view.Ago(e); known {
				age, color = cli.Uptime(int64(ago.Seconds())), ActiveColor(ago)
			}
			_, _ = fmt.Fprintf(out, "  %s  %s  %s  %s\n", pad(FolderColor, project(e), projectWidth),
				pad(MachineColor, machine(e), machineWidth), pad(color, age, len(activeHeading)), e.Headline(view.Now))
			if view.verbose {
				writeDetails(out, e)
			}
			writeJobs(out, e.Jobs, view.Now, "      ", saysAt)
			view.writeLinks(out, e, "      ", saysAt)
		}
	}
}

// Order is that of the agents within each group: those on idle machines first,
// then those that have waited longest.
func (v View) Order(entries []Entry) []Entry {
	ordered := slices.Clone(entries)
	slices.SortStableFunc(ordered, func(a, b Entry) int {
		rank := func(e Entry) int {
			if slices.Contains(v.Idle, e.Host) {
				return 0
			}
			return 1
		}
		aAgo, _ := v.Ago(a)
		bAgo, _ := v.Ago(b)
		return cmp.Or(rank(a)-rank(b), cmp.Compare(bAgo, aAgo))
	})
	return ordered
}

// Headline is what an agent's one line says.
func (e Entry) Headline(now time.Time) string {
	asks := e.Asks()
	switch {
	case e.Group() == GroupJob:
		return jobsText(e.Jobs, now)
	case e.State() != StateWaiting && e.Ai != nil:
		return Clip(OneLine(e.Ai.Doing), summaryChars)
	case len(asks) > 1:
		return fmt.Sprintf("%s (+%d more)", asks[0], len(asks)-1)
	case len(asks) == 1:
		return asks[0]
	case e.State() == StateWaiting:
		return "Answer: a prompt in its terminal"
	case e.noMessages():
		return "no messages yet"
	}
	asked, said := e.quotes()
	return cmp.Or(said, asked, OneLine(e.Error), "no messages yet")
}

// writeDetails prints what --verbose adds below an agent's line.
func writeDetails(out *strings.Builder, e Entry) {
	about := cli.Dash(e.AgentCLI)
	if e.GitBranch != "" {
		about = cli.Dash(e.GitBranch) + " · " + about
	}
	_, _ = fmt.Fprintf(out, "      %-7s  %s\n", "on", about)
	if e.State() != StateWaiting && e.Group() != GroupJob {
		return // the line already says what it's doing
	}
	if e.Ai != nil {
		_, _ = fmt.Fprintf(out, "      %-7s  %s\n", "doing", Clip(OneLine(e.Ai.Doing), summaryChars))
	}
	for i, ask := range e.Asks() {
		if i > 0 {
			_, _ = fmt.Fprintf(out, "      %-7s  %s\n", "also", ask)
		}
	}
}

// writeLinks prints a line for each link: the URL in full, or with short a label
// that the terminal opens it from (an OSC 8 hyperlink), and after it what the
// model says the link is for, from the column aboutAt if the label leaves room.
func (v View) writeLinks(out *strings.Builder, e Entry, indent string, aboutAt int) {
	for _, l := range e.Links {
		kind, text := l.Kind, l.URL
		if kind == LinkPR {
			kind = "PR"
		}
		if v.short {
			label := l.Label()
			// The URL is only the characters that links.go lets through.
			text = "\x1b]8;;" + l.URL + "\x1b\\" + v.Color("4", label) + "\x1b]8;;\x1b\\"
			if about := e.LinkAbouts[l.URL].Text(l.Kind); about != "" {
				// 9 is the width of the kind and the space after it.
				text += strings.Repeat(" ", max(aboutAt-len(indent)-9-utf8.RuneCountInString(label), 2)) + about
			}
		}
		_, _ = fmt.Fprintf(out, "%s%-7s  %s\n", indent, kind, text)
	}
}
