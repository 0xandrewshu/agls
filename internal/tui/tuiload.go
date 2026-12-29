package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"agls/internal/summary"

	"agls/internal/cli"

	tea "github.com/charmbracelet/bubbletea"
)

// The groups of the list that are only there during the first load.
const (
	groupFound       = "FOUND"
	groupSummarizing = "SUMMARIZING"
)

type listGroup struct{ name, color string }

func listGroups() []listGroup {
	var groups []listGroup
	for _, g := range summary.Groups {
		groups = append(groups, listGroup{g.Name, g.Color})
	}
	return append(groups, listGroup{groupFound, "1"}, listGroup{groupSummarizing, "1"})
}

// firstLoad is what is known before the agents have all been read.
type firstLoad struct {
	started     time.Time
	stage       string
	done, total int
	machines    []string
	answers     map[string]string // what each machine that replied said
	agents      []summary.Entry   // in the order found
	unread      map[agentKey]bool
	summarizing bool
}

func spin() tea.Cmd {
	return tea.Tick(cli.ProgressTick, func(time.Time) tea.Msg { return spinMsg{} })
}

func (m tuiModel) spinner() string { return string(cli.Spinner[m.frame%len(cli.Spinner)]) }

// markSummarizing notes which agents wait for the model. The first message of a
// load has all agents, and later ones those it has finished.
func (m *tuiModel) markSummarizing(entries []summary.Entry) {
	m.checking = false
	if m.summarizing == nil {
		m.summarizing = map[agentKey]bool{}
	}
	for _, e := range entries {
		if e.Unsummarized() {
			m.summarizing[keyOf(e)] = true
		} else {
			delete(m.summarizing, keyOf(e))
		}
	}
}

// pending are the machines still to answer.
func (f *firstLoad) pending() []string {
	return slices.DeleteFunc(slices.Clone(f.machines), func(name string) bool { _, ok := f.answers[name]; return ok })
}

// put replaces the agent of an entry with it.
func (f *firstLoad) put(e summary.Entry) {
	for i := range f.agents {
		if keyOf(f.agents[i]) == keyOf(e) {
			f.agents[i] = e
		}
	}
}

// spins reports whether an agent has a spinner beside it: all do until it's known
// which ones the model has to summarize, and then only those, until each is done.
func (m tuiModel) spins(e summary.Entry) bool {
	if m.checking {
		return m.first == nil || !m.first.unread[keyOf(e)] // its headline has one then
	}
	return m.summarizing[keyOf(e)]
}

// loadStep takes what the first load has found out since the last.
func (m *tuiModel) loadStep(msg tea.Msg) {
	f := m.first
	if f == nil {
		return
	}
	switch msg := msg.(type) {
	case stageMsg:
		f.stage, f.done, f.total = msg.stage, msg.done, msg.total
		return
	case summary.AskingMsg:
		f.machines, f.answers = msg.Names, map[string]string{}
		return
	case summary.AnsweredMsg:
		if f.answers == nil {
			f.answers = map[string]string{}
		}
		answer := "✓ " + summary.Count(len(msg.Agents), "agent")
		if !msg.Status.OK {
			answer = "✗ no answer"
		}
		f.answers[msg.Status.Name] = answer
		for _, e := range msg.Agents {
			f.agents = append(f.agents, e)
			f.unread[keyOf(e)] = true
		}
		slices.SortStableFunc(f.agents, func(a, b summary.Entry) int {
			return cmp.Or(cli.CompareMachines(a.Host, b.Host), cli.CompareKnown(a.CWD, b.CWD))
		})
	case summary.ReadMsg:
		delete(f.unread, keyOf(msg.Entry))
		f.put(msg.Entry)
	case summary.SummarizedMsg:
		f.summarizing = true
		for _, e := range msg.Entries {
			delete(f.unread, keyOf(e))
			f.put(e)
		}
	}
	m.arrange(f.agents, nil)
}

// groupOf is the group an agent is listed in. Until its summary is in, one that
// will get one is apart, as that decides what it needs.
func (m tuiModel) groupOf(e summary.Entry) string {
	switch f := m.first; {
	case f == nil:
		return e.Group()
	case e.Background:
		return summary.GroupBackground
	case !f.summarizing:
		return groupFound
	case awaitsSummary(e):
		return groupSummarizing
	}
	return e.Group()
}

// awaitsSummary reports whether, while summaries are being written, the agent's
// is still to come.
func awaitsSummary(e summary.Entry) bool {
	return e.Unsummarized() && e.State() != summary.StateWorking
}

// headline is an agent's line in the list.
func (m tuiModel) headline(e summary.Entry) string {
	if m.first != nil && m.first.unread[keyOf(e)] {
		return m.spinner() + " reading…"
	}
	return e.Headline(m.now)
}

func (m tuiModel) loadingHeader(states []string) string {
	f := m.first
	s := m.view.Color("1", "agls")
	doing := "finding agents…"
	switch {
	case f.summarizing:
		doing = "summarizing…"
		left := 0
		for _, e := range m.agents {
			if awaitsSummary(e) {
				left++
			}
		}
		s += " · " + summary.Count(len(m.agents), "agent") + ": " + strings.Join(states, ", ")
		if left > 0 {
			s += fmt.Sprintf(", %d to summarize", left)
		}
	case len(m.agents) > 0:
		s += " · " + summary.Count(len(m.agents), "agent")
		if f.stage != "Finding agents" && f.stage != "" {
			doing = "reading conversations…"
		}
	}
	return s + " · " + m.view.Color(dimColor, doing)
}

// progressLine is where the first load has got to, as summary's progress shows
// it, or without the bar.
func (m tuiModel) progressLine(bar bool) string {
	f := m.first
	p := cli.Progress{Stage: cmp.Or(f.stage, "Finding agents"), Done: f.done, Total: f.total, Frame: m.frame}
	// Finding them counts no steps of its own, so count the machines.
	if p.Total == 0 && len(f.machines) > 1 {
		p.Done, p.Total = len(f.answers), len(f.machines)
	}
	elapsed := max(m.now.Sub(f.started), 0)
	if !bar && p.Total > 0 {
		return fmt.Sprintf("%c %s %d/%d  %ds", cli.Spinner[p.Frame%len(cli.Spinner)], p.Stage, min(p.Done, p.Total), p.Total, int(elapsed.Seconds()))
	}
	return p.Line(elapsed)
}

// waiting is the screen while no agent has been found.
func (m tuiModel) waiting(height int) []string {
	f := m.first
	var lines []string
	for _, name := range f.machines {
		answer, ok := f.answers[name]
		color := replyColor
		if !ok {
			answer, color = m.spinner()+" asking…", dimColor
		}
		lines = append(lines, m.view.Color(summary.MachineColor, fit(cli.Dash(name), 14))+" "+m.view.Color(color, answer))
	}
	hint := []string{
		m.view.Color(dimColor, "Agents appear here as each machine answers."),
		m.view.Color(dimColor, "q quits at any time."),
	}
	if !m.split() {
		return column(append(append(lines, ""), hint...), m.width, height)
	}
	list, right := column(lines, m.listWidth(), height), column(hint, m.detailWidth(), height)
	bar := m.view.Color(dimColor, "│")
	for i := range list {
		list[i] += bar + " " + right[i]
	}
	return list
}
