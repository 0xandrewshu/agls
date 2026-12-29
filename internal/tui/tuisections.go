package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"agls/internal/summary"

	"agls/internal/cli"
)

// Each group of the list is a section: a title that can be selected, and its
// agents, which can be collapsed away. The sections that are listed are numbered
// from 1 as their keys, so a group with no agents takes no number.
//
// The sections are by what the agents need, or by machine. A machine's section
// is named with machineMark before the name, which no group has, so that the two
// kinds are told apart and each keeps what was collapsed.

const machineMark = "@"

// sectionOf is the section an agent is listed in.
func (m tuiModel) sectionOf(e summary.Entry) string {
	if m.byMachine {
		return machineMark + e.Host
	}
	return m.groupOf(e)
}

// sectionName is how a section is titled.
func sectionName(section string) string {
	if host, ok := strings.CutPrefix(section, machineMark); ok {
		return cli.Dash(host)
	}
	return section
}

// regroup lists the agents again after the kind of section was changed.
func (m *tuiModel) regroup() {
	if m.first != nil {
		m.arrange(m.first.agents, nil)
	} else {
		m.arrange(m.result.Entries, m.result.Idle)
	}
	m.reset()
}

// listRow is something the cursor can be on: a section's title, with agent -1,
// or one of its agents.
type listRow struct {
	group string
	agent int
}

// sections are the groups that are listed, from the top.
func (m tuiModel) sections() []string {
	var groups []string
	for _, r := range m.rows() {
		if r.agent < 0 {
			groups = append(groups, r.group)
		}
	}
	return groups
}

// sectionKey is the number that goes to a listed section.
func (m tuiModel) sectionKey(group string) int { return slices.Index(m.sections(), group) + 1 }

// rows are what is listed, from the top.
func (m tuiModel) rows() []listRow {
	var rows []listRow
	group := ""
	for i, e := range m.agents {
		if name := m.sectionOf(e); name != group {
			group = name
			rows = append(rows, listRow{group, -1})
		}
		if !m.closed[group] {
			rows = append(rows, listRow{group, i})
		}
	}
	return rows
}

// cursorRow is the row the cursor is on, among rows.
func (m tuiModel) cursorRow(rows []listRow) int {
	return max(0, slices.IndexFunc(rows, func(r listRow) bool {
		if m.onGroup != "" {
			return r.agent < 0 && r.group == m.onGroup
		}
		return r.agent == m.selected
	}))
}

// moveTo puts the cursor on a row.
func (m *tuiModel) moveTo(r listRow) {
	group, selected := "", r.agent
	if r.agent < 0 {
		group, selected = r.group, m.selected
	}
	if group != m.onGroup || selected != m.selected {
		m.onGroup, m.selected = group, selected
		m.reset()
	}
}

// move moves the cursor up or down the list.
func (m *tuiModel) move(by int) {
	rows := m.rows()
	if len(rows) > 0 {
		m.moveTo(rows[max(0, min(m.cursorRow(rows)+by, len(rows)-1))])
	}
}

// toggle collapses a section, or opens it.
func (m *tuiModel) toggle(group string) {
	m.closed[group] = !m.closed[group]
	m.reset()
}

// goToSection puts the cursor on the title of the section with a number, or if it
// is there, collapses or opens it. A number past the last goes to the last.
func (m *tuiModel) goToSection(number int) {
	groups := m.sections()
	if len(groups) == 0 {
		return
	}
	group := groups[min(number, len(groups))-1]
	m.unfocus() // to show the list and use it
	if m.onGroup == group {
		m.toggle(group)
		return
	}
	m.moveTo(listRow{group, -1})
}

// keepCursor finds the cursor's place after the agents were listed again. It
// stays on the same section or agent if the user has moved it, and else it goes
// to the first agent in sight.
func (m *tuiModel) keepCursor(was agentKey, had bool) {
	defer func() {
		if m.onGroup != "" {
			m.unfocus()
		}
	}()
	rows := m.rows()
	if m.touched {
		if m.onGroup != "" && slices.ContainsFunc(rows, func(r listRow) bool { return r.agent < 0 && r.group == m.onGroup }) {
			return
		}
		for i, e := range m.agents {
			if had && keyOf(e) == was {
				m.onGroup, m.selected = "", i
				m.closed[m.sectionOf(e)] = false // it may have moved to a collapsed one
				return
			}
		}
	}
	m.onGroup, m.selected = "", 0
	if i := slices.IndexFunc(rows, func(r listRow) bool { return r.agent >= 0 }); i >= 0 {
		m.selected = rows[i].agent
	} else if len(rows) > 0 {
		m.onGroup = rows[0].group
	}
}

// inSection are the agents of a group.
func (m tuiModel) inSection(group string) []summary.Entry {
	var in []summary.Entry
	for _, e := range m.agents {
		if m.sectionOf(e) == group {
			in = append(in, e)
		}
	}
	return in
}

// sectionTitle is a section's line in the list.
func (m tuiModel) sectionTitle(group string, width int) string {
	arrow := "▾ "
	if m.closed[group] {
		arrow = "▸ "
	}
	title := fmt.Sprintf("%s (%d)", sectionName(group), m.sectionKey(group))
	color := "1"
	if strings.HasPrefix(group, machineMark) {
		color = "1;" + summary.MachineColor
	}
	for _, g := range listGroups() {
		if g.name == group {
			color = g.color
		}
	}
	selected := m.onGroup == group
	if selected && !m.colors {
		arrow = "> " + arrow
	}
	agents := m.view.Color(dimColor, summary.Count(len(m.inSection(group)), "agent"))
	line := split2(m.view.Color(color, arrow+title), agents, max(width-1, 1))
	if selected {
		line = m.selection(line)
	}
	return line
}

// sectionHint says what a section is.
func sectionHint(group string) string {
	for _, g := range summary.Groups {
		if g.Name == group {
			return g.Hint
		}
	}
	return ""
}

// writeSection is the right side when a section's title is selected: all of its
// agents and what each says in the list.
func (m tuiModel) writeSection(d *detailWriter) {
	home := cli.UserHome()
	for _, e := range m.inSection(m.onGroup) {
		project := summary.Clip(cli.Dash(cmp.Or(e.ProjectName, cli.TablePath(e.CWD, home))), summary.NameChars)
		age := ""
		if ago, known := m.view.Ago(e); known {
			age = cli.Uptime(int64(ago.Seconds()))
		}
		host, hostColor := cli.Dash(e.Host), summary.MachineColor
		if m.byMachine { // the machine is the section, so say what the agent needs
			host, hostColor = strings.ToLower(m.groupOf(e)), dimColor
		}
		d.lines = append(d.lines, detailLine{
			text:  strings.TrimSpace(project + " " + host + " " + age),
			shown: m.view.Color(summary.FolderColor, project) + " " + m.view.Color(hostColor, host) + " " + m.view.Color(dimColor, age),
		})
		d.add("  ", "", "", m.headline(e))
		d.blank()
	}
	verb := "collapses"
	if m.closed[m.onGroup] {
		verb = "opens"
	}
	hint := "enter " + verb + " this section"
	d.add("", "", dimColor, fmt.Sprintf("%s · %d does too", hint, m.sectionKey(m.onGroup)))
}
