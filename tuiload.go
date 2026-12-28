package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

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
	for _, g := range summaryGroups {
		groups = append(groups, listGroup{g.name, g.color})
	}
	return append(groups, listGroup{groupFound, "1"}, listGroup{groupSummarizing, "1"})
}

// firstLoad is what is known before the agents have all been read.
type firstLoad struct {
	started     time.Time
	frame       int
	stage       string
	done, total int
	machines    []string
	answers     map[string]string // what each machine that replied said
	agents      []summaryEntry    // in the order found
	unread      map[agentKey]bool
	summarizing bool
}

func spin() tea.Cmd {
	return tea.Tick(progressTick, func(time.Time) tea.Msg { return spinMsg{} })
}

func (f *firstLoad) spinner() string { return string(spinner[f.frame%len(spinner)]) }

// pending are the machines still to answer.
func (f *firstLoad) pending() []string {
	return slices.DeleteFunc(slices.Clone(f.machines), func(name string) bool { _, ok := f.answers[name]; return ok })
}

// put replaces the agent of an entry with it.
func (f *firstLoad) put(e summaryEntry) {
	for i := range f.agents {
		if keyOf(f.agents[i]) == keyOf(e) {
			f.agents[i] = e
		}
	}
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
	case askingMsg:
		f.machines, f.answers = msg.names, map[string]string{}
		return
	case answeredMsg:
		if f.answers == nil {
			f.answers = map[string]string{}
		}
		answer := "✓ " + count(len(msg.agents), "agent")
		if !msg.status.OK {
			answer = "✗ no answer"
		}
		f.answers[msg.status.Name] = answer
		for _, e := range msg.agents {
			f.agents = append(f.agents, e)
			f.unread[keyOf(e)] = true
		}
		slices.SortStableFunc(f.agents, func(a, b summaryEntry) int {
			return cmp.Or(compareMachines(a.Host, b.Host), compareKnown(a.CWD, b.CWD))
		})
	case readMsg:
		delete(f.unread, keyOf(msg.entry))
		f.put(msg.entry)
	case summarizedMsg:
		f.summarizing = true
		for _, e := range msg.entries {
			delete(f.unread, keyOf(e))
			f.put(e)
		}
	}
	m.arrange(f.agents, nil)
}

// groupOf is the group an agent is listed in. Until its summary is in, one that
// will get one is apart, as that decides what it needs.
func (m tuiModel) groupOf(e summaryEntry) string {
	switch f := m.first; {
	case f == nil:
		return e.group()
	case !f.summarizing:
		return groupFound
	case e.unsummarized() && e.state() != stateWorking:
		return groupSummarizing
	}
	return e.group()
}

// headline is an agent's line in the list.
func (m tuiModel) headline(e summaryEntry) string {
	if m.first != nil && m.first.unread[keyOf(e)] {
		return m.first.spinner() + " reading…"
	}
	return e.headline(m.now)
}

func (m tuiModel) loadingHeader(states []string) string {
	f := m.first
	s := m.view.color("1", "agls")
	doing := "finding agents…"
	switch {
	case f.summarizing:
		doing = "summarizing…"
		left := 0
		for _, e := range m.agents {
			if m.groupOf(e) == groupSummarizing {
				left++
			}
		}
		s += " · " + count(len(m.agents), "agent") + ": " + strings.Join(states, ", ")
		if left > 0 {
			s += fmt.Sprintf(", %d to summarize", left)
		}
	case len(m.agents) > 0:
		s += " · " + count(len(m.agents), "agent")
		if f.stage != "Finding agents" && f.stage != "" {
			doing = "reading conversations…"
		}
	}
	return s + " · " + m.view.color(dimColor, doing)
}

// progressLine is where the first load has got to, as summary's progress shows
// it, or without the bar.
func (m tuiModel) progressLine(bar bool) string {
	f := m.first
	p := progress{stage: cmp.Or(f.stage, "Finding agents"), done: f.done, total: f.total, frame: f.frame}
	// Finding them counts no steps of its own, so count the machines.
	if p.total == 0 && len(f.machines) > 1 {
		p.done, p.total = len(f.answers), len(f.machines)
	}
	elapsed := max(m.now.Sub(f.started), 0)
	if !bar && p.total > 0 {
		return fmt.Sprintf("%c %s %d/%d  %ds", spinner[p.frame%len(spinner)], p.stage, min(p.done, p.total), p.total, int(elapsed.Seconds()))
	}
	return p.line(elapsed)
}

// waiting is the screen while no agent has been found.
func (m tuiModel) waiting(height int) []string {
	f := m.first
	var lines []string
	for _, name := range f.machines {
		answer, ok := f.answers[name]
		color := replyColor
		if !ok {
			answer, color = f.spinner()+" asking…", dimColor
		}
		lines = append(lines, m.view.color(machineColor, fit(dash(name), 14))+" "+m.view.color(color, answer))
	}
	hint := []string{
		m.view.color(dimColor, "Agents appear here as each machine answers."),
		m.view.color(dimColor, "q quits at any time."),
	}
	if !m.split() {
		return column(append(append(lines, ""), hint...), m.width, height)
	}
	list, right := column(lines, m.listWidth(), height), column(hint, m.detailWidth(), height)
	bar := m.view.color(dimColor, "│")
	for i := range list {
		list[i] += bar + " " + right[i]
	}
	return list
}
