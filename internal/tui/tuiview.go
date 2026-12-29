package tui

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"agls/internal/summary"

	"github.com/charmbracelet/x/ansi"

	"agls/internal/cli"
)

const (
	// Narrower than this, only one side is shown at a time.
	splitWidth = 80
	minList    = 30
	maxList    = 58
	dimColor   = "38;5;245"
	linkColor  = "4;38;5;117"
	activeTab  = "1;38;5;234;48;5;252" // the choice in the menu
	stripColor = "48;5;237"
	rowColor   = "48;5;236"
	// Light yellow, with dark text, is behind what the keys act on, and dim gray behind what is
	// selected on the other side: the row of the list, or the tabs.
	litColor    = "38;5;234;48;5;229"
	dimRow      = "48;5;236"
	litTab      = "1;38;5;234;48;5;208" // the tab shown, on a lit strip
	dimTab      = "1;38;5;255;48;5;243" // and on a dim one
	headColor   = "38;5;247"            // of an agent's line in the list
	matchColor  = "7"
	promptColor = "1;38;5;221"
	replyColor  = "1;38;5;71"
	// currentColor is behind the prompt the cursor is on.
	currentColor = "48;5;240"
	focusColor   = "1;38;5;117" // of the list of hotkeys
	behindColor  = "38;5;239"   // of the screen behind the list of hotkeys
	orangeColor  = "1;38;5;208" // of the headings of the Summary tab
)

// Rows above and below the two sides, and above the right side's text.
const (
	headerRows = 2
	footerRows = 1
	tabRows    = 4
)

// detailLine is a line of the right side. Text is what a search looks in; shown
// is the same with its colors and links, or "" to print text as it is.
type detailLine struct {
	text, shown string
	prompt      bool // the first of a prompt of the user
}

func (m tuiModel) split() bool       { return !m.full && m.width >= splitWidth }
func (m tuiModel) bodyHeight() int   { return max(m.height-headerRows-footerRows, 1) }
func (m tuiModel) detailHeight() int { return max(m.bodyHeight()-tabRows, 1) }
func (m tuiModel) listWidth() int    { return max(minList, min(m.width*40/100, maxList)) }

func (m tuiModel) detailWidth() int {
	if m.split() {
		return max(m.width-m.listWidth()-3, 1)
	}
	return max(m.width-2, 1)
}

// fit cuts or pads a line to exactly a width.
func fit(s string, width int) string {
	if ansi.StringWidth(s) > width {
		s = ansi.Truncate(s, width, "…")
	}
	return s + strings.Repeat(" ", max(width-ansi.StringWidth(s), 0))
}

// paint gives a whole line a background, which the colors within it keep.
func (m tuiModel) paint(code, line string) string {
	if !m.colors {
		return line
	}
	on := "\x1b[" + code + "m"
	return on + strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+on) + "\x1b[0m"
}

// split2 puts one text at the left of a line and another at its right, cutting
// the left one if there isn't room for both.
func split2(left, right string, width int) string {
	room := width - ansi.StringWidth(right) - 2
	if room < 1 {
		return fit(left, width)
	}
	return fit(left, room) + "  " + right
}

// clean is a text of a conversation made safe to print: no control characters.
func clean(s string) string {
	return cli.ReplaceControls(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\t", "    "))
}

// View draws the screen.
func (m tuiModel) View() string {
	out := []string{fit(m.topLine(), m.width), fit(m.notice(), m.width)}
	height := m.bodyHeight()
	switch {
	case len(m.agents) == 0 && m.first != nil:
		out = append(out, m.waiting(height)...)
	case len(m.agents) == 0:
		out = append(out, column([]string{" No running Claude or Codex agents."}, m.width, height)...)
	case m.split():
		list, detail := column(m.list(m.listWidth(), height), m.listWidth(), height), m.right(height)
		bar := m.view.Color(dimColor, "│")
		if m.focused && !m.colors { // without the gray, the edge says which side
			bar = "┃"
		}
		for i := range height {
			out = append(out, list[i]+bar+" "+detail[i])
		}
	case m.width < splitWidth && !m.focused:
		out = append(out, column(m.list(m.width, height), m.width, height)...)
	default:
		for _, line := range m.right(height) {
			out = append(out, " "+line)
		}
	}
	if m.menu {
		m.drawMenu(out)
	}
	out = append(out, fit(m.footer(), m.width))
	if m.keys {
		m.drawHotkeys(out)
	}
	// A terminal too short for all of it gets the top.
	return strings.Join(out[:min(len(out), max(m.height, 1))], "\n")
}

// column is lines cut and padded to fill a box.
func column(lines []string, width, height int) []string {
	out := make([]string, height)
	for i := range out {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out[i] = fit(line, width)
	}
	return out
}

// topLine is the header, and at its right how old the agents are, or the progress
// of the first load.
func (m tuiModel) topLine() string {
	header := m.header()
	if m.first == nil {
		updated := "updated " + cli.Uptime(int64(max(m.now.Sub(m.loadedAt), 0)/time.Second)) + " ago"
		if m.loading {
			updated = "refreshing…"
		}
		return split2(header, m.view.Color(dimColor, updated), m.width)
	}
	bar := m.progressLine(true)
	fits := func() bool { return ansi.StringWidth(header)+ansi.StringWidth(bar)+2 <= m.width }
	// A narrow terminal first loses the header's last words, which say what the
	// progress does too, then the bar, and then the header's end.
	if i := strings.LastIndex(header, " · "); !fits() && i >= 0 {
		header = header[:i]
	}
	if !fits() {
		bar = m.progressLine(false)
	}
	return split2(header, bar, m.width)
}

func (m tuiModel) header() string {
	var states []string
	counts := map[string]int{}
	for _, e := range m.agents {
		state := e.State()
		if e.Group() == summary.GroupJob {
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
	if m.first != nil {
		return m.loadingHeader(states)
	}
	s := m.view.Color("1", "agls") + " · " + summary.Count(len(m.agents), "agent")
	if len(states) > 0 {
		s += ": " + strings.Join(states, ", ")
	}
	// Last, as a narrow terminal cuts the end.
	switch n := len(m.result.Idle); n {
	case 0:
	case 1:
		s += " · nothing working on " + m.view.Color(summary.MachineColor, cli.Dash(m.result.Idle[0]))
	default:
		s += " · nothing working on " + summary.Count(n, "machine")
	}
	return s
}

// notice is what went wrong, if anything did.
func (m tuiModel) notice() string {
	if m.first != nil {
		return ""
	}
	warning := func(text string) string { return m.view.Color("38;5;208", summary.OneLine(text)) }
	if m.loadError != "" {
		return warning("refresh failed: " + m.loadError)
	}
	var failed []string
	for _, h := range m.result.Hosts {
		if !h.OK {
			failed = append(failed, h.Name)
		}
	}
	if len(failed) > 0 {
		return warning("no answer from: " + strings.Join(failed, ", "))
	}
	// Its first line says why; agls summary prints how to turn summaries on.
	first, _, _ := strings.Cut(m.result.Notice, "\n")
	if strings.HasPrefix(first, "AI summaries are off, so these are quotes.") {
		first = `AI summaries are off; "agls summary" says how to turn them on`
	}
	return m.view.Color(dimColor, summary.OneLine(first))
}

func (m tuiModel) footer() string {
	right := m.controls()
	switch {
	case m.typing:
		return split2("/"+m.query+"█", right, m.width)
	case m.status != "":
		return split2(summary.OneLine(m.status), right, m.width)
	}
	enter := "enter focus"
	switch {
	case m.onGroup != "" && m.closed[m.onGroup]:
		enter = "enter open"
	case m.onGroup != "":
		enter = "enter collapse"
	}
	grouping := "g by machine" // what the key switches to
	if m.byMachine {
		grouping = "g by need"
	}
	// The keys used most; ? lists the rest.
	keys := []string{"↑↓ move", enter, grouping, "[t]op [b]ottom", "←→ tabs", "? hotkeys", "q quit"}
	if m.focused {
		keys = []string{"↑↓ scroll", "enter back", "[t]op [b]ottom", "←→ tabs", "? hotkeys", "q quit"}
		if m.tab == tabTranscript {
			keys = slices.Insert(keys, 2, "[ ] prompts")
		}
	}
	// A narrow terminal loses hints before the last two, which say how to find
	// the others and how to leave.
	room := m.width - ansi.StringWidth(right) - 2
	for len(keys) > 2 && ansi.StringWidth(strings.Join(keys, " · ")) > room {
		keys = slices.Delete(keys, len(keys)-3, len(keys)-2)
	}
	return split2(m.view.Color(dimColor, strings.Join(keys, " · ")), right, m.width)
}

// hotkeys is what ? lists, by theme.
var hotkeys = []struct {
	theme string
	keys  [][2]string
}{
	{"Move, on the lit side", [][2]string{
		{"↑ ↓, j k", "rows, or 5 lines"},
		{"d u", "half a screen"},
		{"t b", "top and bottom"},
		{"← →, h l", "Summary, Transcript, Links"},
		{"enter, tab", "light the other side"},
		{"esc", "back to the list"},
	}},
	{"List", [][2]string{
		{"1-9", "go to a section, then collapse"},
		{"g", "group by machine or need"},
	}},
	{"Search", [][2]string{
		{"/", "search the right side"},
		{"n N", "next and previous match"},
		{"esc", "clear the search"},
	}},
	{"Right side", [][2]string{
		{"[ ]", "your previous and next prompt"},
		{"c", "tool calls, in a transcript"},
		{"f", "full screen, and back"},
	}},
	{"App", [][2]string{
		{"r", "refresh"},
		{"a", "auto-refresh"},
		{"q", "quit"},
	}},
}

// A wide terminal gets the themes in two columns, the second from this one.
const (
	hotkeyColumn  = 44
	secondColumn  = 3
	twoColumnsMin = 2*hotkeyColumn + 6
)

// hotkeyLines are some themes, each a heading and its keys, a line apart.
func (m tuiModel) hotkeyLines(from, to int) []string {
	var lines []string
	for i, group := range hotkeys[from:to] {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.view.Color(orangeColor, group.theme))
		for _, k := range group.keys {
			lines = append(lines, "  "+m.view.Color(promptColor, fit(k[0], 11))+k[1])
		}
	}
	return lines
}

// hotkeyBody is the list of hotkeys and the width of its box.
func (m tuiModel) hotkeyBody() (int, []string) {
	lines := m.hotkeyLines(0, len(hotkeys))
	width := min(hotkeyColumn+4, m.width)
	if m.width >= twoColumnsMin {
		left, right := m.hotkeyLines(0, secondColumn), m.hotkeyLines(secondColumn, len(hotkeys))
		width, lines = twoColumnsMin, make([]string, max(len(left), len(right)))
		for i := range lines {
			if i < len(left) {
				lines[i] = left[i]
			}
			lines[i] = fit(lines[i], hotkeyColumn+2)
			if i < len(right) {
				lines[i] += right[i]
			}
		}
	}
	return width, lines
}

// hotkeyChrome are the rows of the box that aren't the list.
const hotkeyChrome = 5

// hotkeyPages is how many screens the list takes.
func (m tuiModel) hotkeyPages() int {
	_, lines := m.hotkeyBody()
	room := max(m.height-hotkeyChrome, 1)
	return (len(lines) + room - 1) / room
}

// drawHotkeys puts the list of hotkeys in a box in the middle of the screen,
// with everything behind it grayed out so that the box stands apart.
func (m tuiModel) drawHotkeys(screen []string) {
	width, lines := m.hotkeyBody()
	closes := "any key closes"
	if pages, room := m.hotkeyPages(), max(m.height-hotkeyChrome, 1); pages > 1 {
		page := min(m.keyPage, pages-1)
		closes = fmt.Sprintf("space: more (%d/%d) · other keys close", page+1, pages)
		shown := make([]string, room) // the box keeps its height from page to page
		copy(shown, lines[page*room:])
		lines = shown
	}
	inner := max(width-4, 1) // within the border and a space on each side
	edge := func(left, label, right string) string {
		line := left + label + strings.Repeat("─", max(width-2-ansi.StringWidth(label), 0)) + right
		return m.view.Color(focusColor, line)
	}
	row := func(text string) string {
		side := m.view.Color(focusColor, "│")
		return side + " " + fit(text, inner) + " " + side
	}
	box := []string{edge("╭", "─ Hotkeys ", "╮"), row("")}
	for _, line := range lines {
		box = append(box, row(line))
	}
	box = append(box, row(""), row(m.view.Color(dimColor, closes)), edge("╰", "", "╯"))
	top := max((len(screen)-len(box))/2, 0)
	left := max((m.width-width)/2, 0)
	for i, line := range screen {
		plain := fit(ansi.Strip(line), m.width)
		at := i - top
		if at < 0 || at >= len(box) {
			screen[i] = m.view.Color(behindColor, plain)
			continue
		}
		before := fit(ansi.Truncate(plain, left, ""), left)
		after := ansi.TruncateLeft(plain, left+width, "")
		screen[i] = m.view.Color(behindColor, before) + m.paint(stripColor, box[at]) + m.view.Color(behindColor, after)
	}
}

// controls are at the right of the last line: the keys that read the agents again.
func (m tuiModel) controls() string {
	key := func(k string) string {
		if !m.colors {
			return k
		}
		return "\x1b[4m" + k + "\x1b[24m"
	}
	button := func(color, text string) string { return m.paint(stripColor, m.view.Color(color, " "+text+" ")) }
	refresh := "↻ refresh "
	if m.loading {
		refresh = "↻ refreshing… "
	}
	if m.first == nil {
		refresh += key("(r)")
	}
	if m.first != nil {
		refresh = "↻ loading…"
	}
	autoColor := ""
	if m.rate > 0 {
		autoColor = replyColor
	}
	dot := m.view.Color(dimColor, " · ")
	parts := []string{
		button("", refresh),
		button(autoColor, "⟳ auto: "+rateName(m.rate)+" "+key("(a)")),
	}
	return strings.Join(parts, dot)
}

// drawMenu puts the choices of auto-refresh over the bottom right of the screen.
func (m tuiModel) drawMenu(screen []string) {
	const width = 22
	if m.width < width {
		return
	}
	lines := []string{"Auto-refresh", "↑↓ enter esc"}
	for i, rate := range refreshRates {
		line := "  "
		if rate == m.rate {
			line = "● "
		}
		line += rateName(rate)
		switch {
		case i != m.cursor:
		case m.colors:
			line = m.view.Color(activeTab, fit(line, width-2))
		default:
			line = "> " + line
		}
		lines = append(lines, line)
	}
	// As much as fits, from the choice the cursor is on.
	if len(lines) > len(screen) {
		from := max(0, min(m.cursor+2-len(screen)+1, len(lines)-len(screen)))
		lines = lines[from : from+len(screen)]
	}
	for i, line := range lines {
		row := len(screen) - len(lines) + i
		screen[row] = fit(screen[row], m.width-width) + "\x1b[0m" + m.paint(rowColor, " "+fit(line, width-2)+" ")
	}
}

// list is the agents by group, two lines each, scrolled to show the selected one.
func (m tuiModel) list(width, height int) []string {
	var lines []string
	first, last := 0, 0 // of where the cursor is
	home := cli.UserHome()
	for _, r := range m.rows() {
		if r.agent < 0 {
			if m.onGroup == r.group {
				first, last = len(lines), len(lines)
			}
			lines = append(lines, m.sectionTitle(r.group, width))
			if !m.closed[r.group] {
				lines = append(lines, "")
			}
			continue
		}
		e := m.agents[r.agent]
		selected := m.onGroup == "" && r.agent == m.selected
		mark := "  "
		if selected {
			if !m.colors {
				mark = "▸ "
			}
			first, last = len(lines), len(lines)+1
		}
		age := ""
		if ago, known := m.view.Ago(e); known {
			age = m.view.Color(summary.ActiveColor(ago), cli.Uptime(int64(ago.Seconds())))
		}
		project := summary.Clip(cli.Dash(cmp.Or(e.ProjectName, cli.TablePath(e.CWD, home))), summary.NameChars)
		// Under its machine's title, an agent says what it needs instead.
		where := m.view.Color(summary.MachineColor, cli.Dash(e.Host))
		if m.byMachine {
			where = m.view.Color(dimColor, strings.ToLower(m.groupOf(e)))
		}
		name := m.view.Color(summary.FolderColor, project) + " " + where
		room := max(width-ansi.StringWidth(age)-4, 1)
		headline := ansi.Truncate(m.headline(e), max(width-3, 1), "…")
		said := headColor
		if selected {
			said = "38;5;253" // readable on the dim gray
		}
		busy := "  "
		if m.spins(e) {
			busy = m.view.Color(promptColor, m.spinner()) + " "
		}
		rows := []string{mark + fit(name, room) + " " + age, busy + m.view.Color(said, headline)}
		if selected {
			for j := range rows {
				rows[j] = m.selection(fit(rows[j], width-1))
			}
		}
		lines = append(lines, rows[0], rows[1], "")
	}
	if m.first != nil {
		if names := m.first.pending(); len(names) > 0 {
			lines = append(lines, m.view.Color(dimColor, m.spinner()+" asking "+cli.Dash(strings.Join(names, ", "))+"…"))
		}
	}
	// As little scrolling as shows the selection, from the top.
	top := max(0, last+1-height)
	top = min(top, max(first-1, 0))
	return lines[top:]
}

// right is the right side: which agent, the tabs and the text.
func (m tuiModel) right(height int) []string {
	if m.onGroup != "" {
		return m.sectionRight(height)
	}
	e, ok := m.current()
	if !ok {
		return column(nil, m.detailWidth(), height)
	}
	width := m.detailWidth()
	about := []string{
		m.view.Color(summary.FolderColor, cli.Dash(cmp.Or(e.ProjectName, cli.TablePath(e.CWD, cli.UserHome())))),
		m.view.Color(summary.MachineColor, cli.Dash(e.Host)),
	}
	if e.GitBranch != "" {
		about = append(about, cli.Dash(e.GitBranch))
	}
	var tabs string
	for i, name := range tabNames {
		if i == tabLinks {
			name = fmt.Sprintf("%s (%d)", name, len(e.Links))
		}
		switch {
		case i != m.tab:
			tabs += "  " + name + "  "
		case m.colors && m.focused:
			// The strip is painted after, and this must keep its own colors.
			tabs += "\x1b[" + litTab + "m  " + name + "  \x1b[0m"
		case m.colors:
			tabs += m.view.Color(dimTab, "  "+name+"  ")
		default:
			tabs += " [" + name + "] "
		}
		tabs += m.view.Color(dimColor, "│")
	}
	lines := m.detail()
	top := m.position(len(lines))
	room := m.detailHeight()
	where := ""
	if len(lines) > room {
		where = fmt.Sprintf("%d-%d of %d · ", top+1, min(top+room, len(lines)), len(lines))
	}
	// The tabs come first: a narrow terminal loses the words at the right.
	strip := tabs
	for _, note := range []string{where + "←→ to switch ", where, "←→ to switch "} {
		if note != "" && ansi.StringWidth(tabs)+ansi.StringWidth(note)+2 <= width {
			strip = split2(tabs, m.view.Color(dimColor, strings.TrimSuffix(note, " · ")), width)
			break
		}
	}
	back := dimRow
	if m.focused {
		// The colors made for a dark screen don't read on the light one, so
		// only the tab shown keeps its own.
		shown := "  " + tabNames[m.tab]
		if m.tab == tabLinks {
			shown += fmt.Sprintf(" (%d)", len(e.Links))
		}
		shown += "  "
		back, strip = litColor, strings.Replace(ansi.Strip(strip), shown, "\x1b["+litTab+"m"+shown+"\x1b[0m", 1)
	}
	out := []string{
		split2(strings.Join(about, " · "), m.view.Color(dimColor, m.aboutState(e)), width),
		"",
		m.paint(back, fit(strip, width)),
		"",
	}
	for i := top; i < len(lines) && i < top+room; i++ {
		line := cmp.Or(lines[i].shown, lines[i].text)
		if i == m.match {
			line = m.view.Color(matchColor, lines[i].text)
			if !m.colors {
				line = "> " + lines[i].text
			}
		}
		out = append(out, line)
	}
	return column(out, width, height)
}

// sectionRight is the right side when a section's title is selected.
func (m tuiModel) sectionRight(height int) []string {
	width := m.detailWidth()
	title := sectionName(m.onGroup) + " · " + summary.Count(len(m.inSection(m.onGroup)), "agent")
	out := []string{split2(m.view.Color("1", title), m.view.Color(dimColor, sectionHint(m.onGroup)), width), ""}
	lines := m.detail()
	for i := m.position(len(lines)); i < len(lines) && len(out) < height; i++ {
		line := cmp.Or(lines[i].shown, lines[i].text)
		if i == m.match {
			line = m.view.Color(matchColor, lines[i].text)
		}
		out = append(out, line)
	}
	return column(out, width, height)
}

// selection paints a line the list's selection is on: lit, or dim while the
// keys are on the right side.
func (m tuiModel) selection(line string) string {
	if m.focused {
		return m.paint(dimRow, line)
	}
	return m.paint(litColor, ansi.Strip(line)) // dark text only, to read on it
}

// aboutState is the agent's model, and how long it has waited or been quiet.
func (m tuiModel) aboutState(e summary.Entry) string {
	state := strings.ToLower(e.State())
	if ago, known := m.view.Ago(e); known {
		since := cli.Uptime(int64(ago.Seconds()))
		switch e.State() {
		case summary.StateWaiting:
			state += " " + since
		case summary.StateWorking:
		default:
			state = "last active " + since + " ago"
		}
	}
	return cli.Dash(cmp.Or(e.Model, e.AgentCLI)) + " · " + cli.Dash(state)
}

// detail is all of the right side's text, wrapped to its width.
func (m tuiModel) detail() []detailLine {
	d := &detailWriter{width: m.detailWidth(), view: m.view}
	if m.onGroup != "" {
		m.writeSection(d)
		return d.lines
	}
	e, ok := m.current()
	if !ok {
		return nil
	}
	if m.first != nil && m.first.unread[keyOf(e)] {
		d.add("", "", dimColor, "Reading its conversation…")
		return d.lines
	}
	switch m.tab {
	case tabTranscript:
		m.writeTranscript(d, e)
	case tabLinks:
		writeLinkDetails(d, e)
	default:
		m.writeSummary(d, e)
	}
	return d.lines
}

// stamp is when a message was written, in this machine's time: the hour, and the
// date too if it wasn't today. It is "" if that isn't known.
func stamp(at string, now time.Time) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return ""
	}
	t = t.In(now.Location())
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("3:04 PM")
	}
	return t.Format("Jan 2 3:04 PM")
}

// stamped writes a message with its time at the right of its first line, and the
// whole of it narrow enough to leave room for that.
func (d *detailWriter) stamped(at string, write func()) {
	when := stamp(at, d.view.Now)
	// A narrow side keeps the room for the text.
	if when == "" || d.width < 40 {
		write()
		return
	}
	start, width := len(d.lines), d.width
	d.width -= len(when) + 2
	write()
	d.width = width
	if len(d.lines) > start {
		first := &d.lines[start]
		room := width - len(when)
		first.shown = fit(cmp.Or(first.shown, first.text), room) + d.view.Color(dimColor, when)
		first.text = fit(first.text, room) + when
	}
}

type detailWriter struct {
	width int
	view  summary.View
	lines []detailLine
}

// marker is a line's indent and the start of a list item, which its further
// lines are indented past.
var marker = regexp.MustCompile(`^ *(?:(?:[-*•]|\d+\.|[A-Z]:) +)?`)

// wrap breaks each line of a text to a width, keeping lists readable.
func wrap(text string, width int) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		start := marker.FindString(line)
		if ansi.StringWidth(start) > width/2 {
			start = ""
		}
		// Not its length: a bullet is one column of several bytes.
		indent := ansi.StringWidth(start)
		hang := strings.Repeat(" ", indent)
		for i, part := range strings.Split(ansi.Wrap(line[len(start):], width-indent, ""), "\n") {
			if i == 0 {
				lines = append(lines, start+part)
			} else {
				lines = append(lines, hang+part)
			}
		}
	}
	return lines
}

// add wraps a text after a label. Its further lines are indented as far as the
// label is wide.
func (d *detailWriter) add(label, labelColor, textColor, text string) {
	indent := ansi.StringWidth(label)
	for i, line := range wrap(clean(text), max(d.width-indent, 1)) {
		before, shownBefore := label, d.view.Color(labelColor, label)
		if i > 0 {
			before = strings.Repeat(" ", indent)
			shownBefore = before
		}
		d.lines = append(d.lines, detailLine{text: before + line, shown: shownBefore + d.view.Color(textColor, line)})
	}
}

func (d *detailWriter) heading(color, text string) {
	if len(d.lines) > 0 {
		d.blank()
	}
	d.add("", "", color, text)
}

func (d *detailWriter) blank() { d.lines = append(d.lines, detailLine{}) }

func (m tuiModel) writeSummary(d *detailWriter, e summary.Entry) {
	if e.Error != "" {
		d.add("", "", "38;5;208", "Note: "+summary.OneLine(e.Error))
	}
	if e.Ai != nil {
		d.heading(orangeColor, "Doing")
		d.add("", "", "", summary.OneLine(e.Ai.Doing))
	}
	asks := e.Asks()
	if len(asks) == 0 && e.State() == summary.StateWaiting {
		asks = []string{"Answer: a prompt in its terminal"}
	}
	if len(asks) > 0 {
		d.heading(orangeColor, "Needs you")
		for i, ask := range asks {
			d.add(fmt.Sprintf("%d. ", i+1), "1", "", ask)
		}
	}
	if len(e.Jobs) > 0 {
		d.heading(orangeColor, "Pending jobs")
		for _, j := range e.Jobs {
			text := j.Summary(m.now)
			if about := summary.OneLine(j.About); about != "" {
				text += ": " + about
			}
			d.add("- ", "", "", text)
		}
	}
	// The last prompt, and the final message of the reply: those before it are
	// notes made on the way.
	var asked, said summary.Message
	for _, each := range e.Messages {
		if each.Role == "user" {
			asked, said = each, summary.Message{}
		} else {
			said = each
		}
	}
	titled := func(title, at string) string {
		if when := stamp(at, m.now); when != "" {
			title += " · " + when
		}
		return title
	}
	if asked.Text != "" {
		d.heading(orangeColor, titled("Your last prompt", asked.At))
		d.markdown("", "", "", summary.Clip(asked.Text, summary.PromptChars))
	}
	if said.Text != "" {
		d.heading(orangeColor, titled("Last reply", said.At))
		d.markdown("", "", "", said.Text)
	}
	if len(d.lines) == 0 {
		d.add("", "", dimColor, "No messages yet.")
	}
}

func (m tuiModel) writeTranscript(d *detailWriter, e summary.Entry) {
	messages := e.Messages
	if m.showTools {
		log := m.tools[keyOf(e)]
		switch {
		case !log.loaded:
			d.add("", "", dimColor, "Reading tool calls…")
			return
		case log.err != nil && len(log.messages) == 0:
			d.add("", "", "38;5;208", "Can't read the tool calls: "+summary.OneLine(log.err.Error()))
			d.blank()
		case log.err != nil:
			d.add("", "", "38;5;208", "Some tool calls may be missing: "+summary.OneLine(log.err.Error()))
			d.blank()
			messages = log.messages
		default:
			messages = log.messages
		}
	}
	if len(messages) == 0 {
		d.add("", "", dimColor, cmp.Or(summary.OneLine(e.Error), "No messages yet."))
		return
	}
	current := -1 // the prompt the cursor is on, counted from the first
	if m.focused {
		for _, message := range messages {
			if message.Role == "user" {
				current++
			}
		}
		current = max(current-m.back, 0)
	}
	previous, prompt := "", -1
	for _, message := range messages {
		// Tool calls in a row stay together.
		if previous != "" && (message.Role != "tool" || previous != "tool") {
			d.blank()
		}
		previous = message.Role
		start := len(d.lines)
		switch message.Role {
		case "user":
			prompt++
			// A background sets your prompts apart from the replies while scrolling,
			// and the one the cursor is on has a brighter one and a bar.
			label, color, bar := "you    ", stripColor, ""
			if prompt == current {
				label, color, bar = "▌you   ", currentColor, "▌"
			}
			d.stamped(message.At, func() { d.markdown(label, promptColor, "", message.Text) })
			d.lines[start].prompt = true
			for i := start; i < len(d.lines); i++ {
				line := cmp.Or(d.lines[i].shown, d.lines[i].text)
				if bar != "" && i > start {
					line = m.view.Color(promptColor, bar) + ansi.TruncateLeft(fit(line, d.width), 1, "")
				}
				d.lines[i].shown = m.paint(color, fit(line, d.width))
			}
		case "tool":
			d.stamped(message.At, func() { d.add("tool   ", dimColor, dimColor, summary.OneLine(message.Text)) })
		default:
			d.stamped(message.At, func() { d.markdown("agent  ", replyColor, "", message.Text) })
		}
	}
}

func writeLinkDetails(d *detailWriter, e summary.Entry) {
	if len(e.Links) == 0 {
		d.add("", "", dimColor, "No blocker, plan or PR links in this conversation.")
		return
	}
	for _, l := range e.Links {
		kind := l.Kind
		if kind == summary.LinkPR {
			kind = "PR"
		}
		if len(d.lines) > 0 {
			d.blank()
		}
		// The URL is only the characters that links.go lets through.
		open := func(text string) string { return "\x1b]8;;" + l.URL + "\x1b\\" + text + "\x1b]8;;\x1b\\" }
		label := ansi.Truncate(l.Label(), max(d.width-9, 1), "…")
		d.lines = append(d.lines, detailLine{
			text:  fmt.Sprintf("%-9s%s", kind, label),
			shown: d.view.Color(dimColor, fmt.Sprintf("%-9s", kind)) + open(d.view.Color(linkColor, label)),
		})
		if about := e.LinkAbouts[l.URL].Text(l.Kind); about != "" {
			d.add("         ", "", "", about)
		}
		d.add("         ", "", dimColor, l.URL)
	}
}
