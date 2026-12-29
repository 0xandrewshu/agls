// Package tui is `agls tui`, the full-screen view of the summary.
package tui

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"agls/internal/summary"

	"agls/internal/trace"

	"agls/internal/remote"

	"agls/internal/agent"

	"agls/internal/cli"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/itchyny/gojq"
)

const (
	Syntax = "agls tui [-a,--all-hosts | -H,--host HOST] [-f,--filter-jq EXPR]" +
		cli.SyntaxBreak + "[-t,--timeout 20s]"
	Help = "Usage: " + Syntax + `

Browse what "agls summary" lists, full screen: the agents on the left, grouped by what they
need from you, and on the right the selected one's asks and last reply, its whole conversation,
and its links. It needs a terminal.

The sections are numbered from 1 in the order listed: QUICK, LONG, NOT SUMMARIZED, WAITING
ON A JOB, WORKING, NO MESSAGES YET, NOTHING NEEDED and BACKGROUND. The last two start
collapsed, and BACKGROUND is every background session, whatever it needs. One with no agents
isn't listed and takes no number.

It opens at once and fills in as the agents are found, read and summarized. An agent still
being summarized has a spinner beside it. On a refresh all do, until it's known which need it.

It gets the agents as "agls summary" does, so with "enable_ai = true" under [summary] in the
config file it sends excerpts to Anthropic, at the start and on each refresh. See
"agls summary --help".

Keys that move act on the side that is lit: the list, or the right side.

  up, down, j, k   in the list, move through sections and agents; on the right side,
                   scroll 5 lines
  d, u             half a screen; also pgdn and pgup, and ctrl+d and ctrl+u
  t, b             top and bottom; also home and G
  left, right      Summary, Transcript, Links; also h and l
  enter, tab       light the other side; enter on a section collapses or opens it
  esc              clear a search, and else go back to the list
  [, ]             on the right side of a transcript, your previous and next prompt
  c                in a transcript, show or hide tool calls
  f                the right side full screen, and back
  1 to 9           go to a section, or the last; again, to collapse or open it
  g                group by machine, or by what the agents need
  /, n, N          search the right side; the next and previous match
  ?                list the hotkeys
  r                get the agents again
  a                get them again every so often: off (the default), or 1 to 60 minutes
  q, ctrl+c        quit

A tool call is its tool's name and the file, pattern or description it was given, never a
command or its output, as those can hold secrets. For another machine's agent, c copies its
whole transcript here over SSH and leaves those out here.

Links open with a click in a terminal with OSC 8 hyperlinks. Each is also printed in full.

  -a, -H, -f, -t work as for summary.`
)

// toolsFilter is the conversation with the tools the agent called between it. It
// takes no command or output, only a tool's name and what names its target.
const toolsFilter = `
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {role: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {role: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then
    (.message.content | arrays | .[]
     | if .type == "text" then {role: "agent", text: .text}
       elif .type == "tool_use" then {role: "tool",
         text: ([.name, (.input | objects | .file_path // .description // .pattern // empty | strings)] | join("  "))}
       else empty end)
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {role: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {role: "agent", text: (.payload.item.content | text)}
  elif .type == "response_item" and (.payload.type | . == "function_call" or . == "custom_tool_call")
    then {role: "tool", text: (.payload.name // "tool")}
  elif .type == "response_item" and .payload.type == "local_shell_call" then {role: "tool", text: "shell"}
  else empty end
  | select(.text != null and .text != "");
def number(records): foreach records as $r (0; if $r.role == "user" then . + 1 else . end; {turn: .} + $r);

# Another machine's agls may have applied a filter already; it has no tools then.
if .[0] | type == "object" and has("turn") and has("role") then .[] else number(.[] | .timestamp as $at | said | . + (if $at then {at: $at} else {} end)) end
`

const (
	tabSummary = iota
	tabTranscript
	tabLinks
)

var tabNames = []string{"Summary", "Transcript", "Links"}

// scrollStep is how many lines j and k move the right side.
const scrollStep = 5

// refreshRates are the choices of auto-refresh, in minutes; 0 is off.
var refreshRates = []int{0, 1, 2, 4, 8, 15, 30, 60}

func rateName(minutes int) string {
	if minutes == 0 {
		return "off"
	}
	return fmt.Sprintf("every %dm", minutes)
}

// agentKey tells agents apart across refreshes.
type agentKey struct {
	host, sessionID string
	pid             int
}

func keyOf(e summary.Entry) agentKey { return agentKey{e.Host, e.SessionID, e.PID} }

// toolLog is a conversation with its tool calls, once it has been read.
type toolLog struct {
	messages []summary.Message
	err      error
	loaded   bool
}

type (
	loadedMsg struct {
		result summary.Result
		at     time.Time
		err    error
	}
	toolsMsg struct {
		key        agentKey
		generation int
		log        toolLog
	}
	tickMsg struct{}
	// spinMsg moves the spinners while there are any.
	spinMsg  struct{}
	stageMsg struct {
		stage       string
		done, total int
	}
	// autoMsg is for reading the agents again. A timer set before the rate was
	// last chosen is ignored.
	autoMsg struct{ timer int }
)

// tuiModel is the state of `agls tui`.
type tuiModel struct {
	// load gets the agents again, and readTools one conversation with tool calls.
	load      func() (summary.Result, error)
	readTools func(summary.Entry, []remote.Target) ([]summary.Message, error)

	width, height int
	colors        bool
	now           time.Time

	result     summary.Result
	view       summary.View
	agents     []summary.Entry // in the order listed
	selected   int
	onGroup    string // the section whose title the cursor is on, or "" for an agent
	closed     map[string]bool
	byMachine  bool // the sections are machines, not what the agents need
	loadedAt   time.Time
	loading    bool
	loadError  string
	generation int // of the agents, so that a late read of an older one is dropped

	tab      int
	focused  bool // the keys are the right side's, not the list's
	full     bool // the right side only
	back     int  // the prompt the cursor is on, counted from the newest
	top      int  // first line shown of the right side
	atBottom bool // keep showing its end, as a transcript opens
	rate     int  // minutes between refreshes, 0 for none
	timer    int  // the current one, of autoMsg
	menu     bool
	keys     bool // the list of hotkeys is open
	keyPage  int  // of the list of hotkeys, on a short terminal
	cursor   int  // the choice of refreshRates the menu is on

	showTools bool
	tools     map[agentKey]toolLog

	typing bool // a search
	query  string
	match  int // the line of the current match, or -1
	status string

	// summarizing are the agents whose summaries the model is writing, in the first
	// load or a refresh.
	summarizing map[agentKey]bool
	checking    bool // a load is under way, and which agents those are isn't known yet
	frame       int  // of the spinners
	spinning    bool // a spinMsg is on its way

	first   *firstLoad // nil once the agents have been read
	touched bool       // a key was pressed, so the selection is the user's
	failed  error      // why the first load ended the program
}

func newTUIModel(result summary.Result, at time.Time, colors bool) tuiModel {
	m := tuiModel{
		width: 100, height: 30, colors: colors, now: at, tools: map[agentKey]toolLog{}, match: -1,
		closed: map[string]bool{summary.GroupNothing: true, summary.GroupBackground: true},
	}
	m.setResult(result, at)
	return m
}

// newLoadingModel is for before anything is known.
func newLoadingModel(at time.Time, colors bool) tuiModel {
	m := newTUIModel(summary.Result{}, at, colors)
	m.loading, m.first = true, &firstLoad{started: at, unread: map[agentKey]bool{}}
	m.checking, m.spinning = true, true // Init starts the spinner
	return m
}

// setClock moves on the time that ages are measured from.
func (m *tuiModel) setClock(now time.Time) { m.now, m.view.Now = now, now }

// setResult lists the agents of a result, keeping the selected one selected.
func (m *tuiModel) setResult(result summary.Result, at time.Time) {
	m.result, m.loadedAt, m.now = result, at, at
	m.arrange(result.Entries, result.Idle)
	m.generation++
	m.tools = map[agentKey]toolLog{}
}

// arrange lists agents by section.
func (m *tuiModel) arrange(entries []summary.Entry, idle []string) {
	var was agentKey
	e, had := m.current()
	if had {
		was = keyOf(e)
	}
	m.view = summary.View{Now: m.now, Idle: idle, Colors: m.colors}
	// In the first load, only those with a summary are in an order that means
	// something; the rest stay where they were found.
	ordered := entries
	if m.first == nil {
		ordered = m.view.Order(entries)
	}
	m.agents = nil
	for _, group := range listGroups() {
		for _, e := range ordered {
			if m.groupOf(e) == group.name {
				m.agents = append(m.agents, e)
			}
		}
	}
	if m.byMachine { // each machine's stay in the order above
		slices.SortStableFunc(m.agents, func(a, b summary.Entry) int { return cli.CompareMachines(a.Host, b.Host) })
	}
	m.keepCursor(was, had)
	m.match = -1
}

// current is the agent the cursor is on, if it isn't on a section's title.
func (m tuiModel) current() (summary.Entry, bool) {
	if m.onGroup != "" || m.selected < 0 || m.selected >= len(m.agents) {
		return summary.Entry{}, false
	}
	return m.agents[m.selected], true
}

func tick() tea.Cmd {
	return tea.Tick(30*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// Init starts the clock of "updated N ago", and the first load if there is one.
func (m tuiModel) Init() tea.Cmd {
	if m.first == nil || m.load == nil {
		return tick()
	}
	load := m.load
	return tea.Batch(tick(), spin(), func() tea.Msg {
		result, err := load()
		return loadedMsg{result, time.Now(), err}
	})
}

// Update reacts to a key, a resize or something that has been read.
func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.match = -1
	case tickMsg:
		m.setClock(time.Now())
		return m, tick()
	case loadedMsg:
		m.loading, m.checking, m.summarizing = false, false, nil
		if m.first != nil {
			if msg.err != nil {
				m.failed = msg.err
				return m, tea.Quit
			}
			m.first = nil
		}
		if msg.err != nil {
			m.loadError = msg.err.Error()
			break
		}
		m.loadError = ""
		was, had := m.current()
		m.setResult(msg.result, msg.at)
		// Reading tool calls can copy a transcript from another machine, so that
		// isn't carried to an agent the user didn't move to.
		if e, has := m.current(); has != had || has && keyOf(e) != keyOf(was) {
			m.showTools = false
		}
		return m, m.wantTools()
	case spinMsg:
		m.spinning = m.first != nil || m.checking || len(m.summarizing) > 0
		if m.spinning {
			m.frame++
			m.setClock(time.Now())
			return m, spin()
		}
	case stageMsg, summary.AskingMsg, summary.AnsweredMsg, summary.ReadMsg, summary.SummarizedMsg:
		if msg, ok := msg.(summary.SummarizedMsg); ok {
			m.markSummarizing(msg.Entries)
		}
		m.loadStep(msg)
	case autoMsg:
		if msg.timer != m.timer || m.rate == 0 {
			break
		}
		load := m.refresh()
		return m, tea.Batch(load, m.autoRefresh())
	case toolsMsg:
		if msg.generation == m.generation {
			m.tools[msg.key] = msg.log
		}
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

// refresh reads the agents again, unless that is under way.
func (m *tuiModel) refresh() tea.Cmd {
	if m.loading || m.load == nil {
		return nil
	}
	m.loading, m.checking = true, true
	load := m.load
	read := func() tea.Msg {
		result, err := load()
		return loadedMsg{result, time.Now(), err}
	}
	if m.spinning { // the last load's timer hasn't ended yet
		return read
	}
	m.spinning = true
	return tea.Batch(read, spin())
}

// autoRefresh is the timer of the next refresh, if any.
func (m tuiModel) autoRefresh() tea.Cmd {
	if m.rate == 0 {
		return nil
	}
	timer := m.timer
	return tea.Tick(time.Duration(m.rate)*time.Minute, func(time.Time) tea.Msg { return autoMsg{timer} })
}

// menuKey reacts to a key while the choices of auto-refresh are open.
func (m tuiModel) menuKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		m.cursor = (m.cursor + len(refreshRates) - 1) % len(refreshRates)
	case "down", "j":
		m.cursor = (m.cursor + 1) % len(refreshRates)
	case "esc", "a", "q":
		m.menu = false
	case "enter":
		m.menu, m.rate = false, refreshRates[m.cursor]
		m.timer++
		return m, m.autoRefresh()
	}
	return m, nil
}

// wantTools reads the selected agent's tool calls, if they are shown and not yet
// read.
func (m tuiModel) wantTools() tea.Cmd {
	e, ok := m.current()
	if !ok || !m.showTools || m.tab != tabTranscript || m.readTools == nil {
		return nil
	}
	key := keyOf(e)
	if _, asked := m.tools[key]; asked {
		return nil
	}
	m.tools[key] = toolLog{}
	read, targets, generation := m.readTools, m.result.Targets, m.generation
	return func() tea.Msg {
		messages, err := read(e, targets)
		return toolsMsg{key, generation, toolLog{messages, err, true}}
	}
}

// reset is for showing something else on the right side.
func (m *tuiModel) reset() {
	m.top, m.match, m.status, m.back = 0, -1, "", 0
	m.atBottom = m.tab == tabTranscript && m.onGroup == ""
}

func (m *tuiModel) selectTab(tab int) {
	if tab != m.tab {
		m.tab = tab
		m.reset()
	}
}

// focus gives the keys to the right side, if it shows an agent.
func (m *tuiModel) focus() {
	if _, ok := m.current(); ok && !m.focused {
		m.focused, m.back = true, 0
		m.showPrompt()
	}
}

// switchSides moves the keys to the other side.
func (m *tuiModel) switchSides() {
	if m.focused {
		m.unfocus()
	} else {
		m.focus()
	}
}

// unfocus gives them back to the list.
func (m *tuiModel) unfocus() { m.focused, m.full = false, false }

// promptLines are the first lines of your prompts on the right side.
func (m tuiModel) promptLines() []int {
	var found []int
	for i, line := range m.detail() {
		if line.prompt {
			found = append(found, i)
		}
	}
	return found
}

// showPrompt scrolls a focused transcript up to the prompt the cursor is on, if
// it is out of sight above.
func (m *tuiModel) showPrompt() {
	if !m.focused || m.tab != tabTranscript {
		return
	}
	if prompts := m.promptLines(); len(prompts) > 0 {
		at := prompts[max(len(prompts)-1-m.back, 0)]
		if at < m.position(len(m.detail())) {
			m.scrollTo(at)
		}
	}
}

// movePrompt moves the cursor to an older or newer prompt, and shows it from the
// top, or as near as the end of the text allows.
func (m *tuiModel) movePrompt(by int) {
	prompts := m.promptLines()
	if len(prompts) == 0 {
		return
	}
	m.back = max(0, min(m.back-by, len(prompts)-1))
	m.scrollTo(prompts[len(prompts)-1-m.back])
}

// jumpToEnd goes to the top or bottom of the side that has the keys: the first
// or last row of the list, or the start or end of the right side, where the
// cursor goes to your oldest or newest prompt.
func (m *tuiModel) jumpToEnd(bottom bool) {
	if !m.focused {
		if bottom {
			m.move(len(m.rows()))
		} else {
			m.move(-len(m.rows()))
		}
		return
	}
	if bottom {
		m.back = 0
		m.scrollTo(len(m.detail()))
	} else {
		m.back = max(len(m.promptLines())-1, 0)
		m.scrollTo(0)
	}
}

// scrollTo shows the right side from a line, within what there is.
func (m *tuiModel) scrollTo(top int) {
	last := max(len(m.detail())-m.detailHeight(), 0)
	m.top = max(0, min(top, last))
	m.atBottom = m.top == last
}

// position is the first line shown of the right side.
func (m tuiModel) position(lines int) int {
	last := max(lines-m.detailHeight(), 0)
	if m.atBottom {
		return last
	}
	return max(0, min(m.top, last))
}

func (m tuiModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.typing {
		m.typeSearch(msg)
		return m, nil
	}
	if m.menu {
		return m.menuKey(key)
	}
	if m.keys {
		// space turns the page of a list that doesn't fit, and any other key closes.
		if pages := m.hotkeyPages(); pages > 1 && key == " " {
			m.keyPage = (m.keyPage + 1) % pages
			return m, nil
		}
		m.keys = false
		return m, nil
	}
	m.status, m.touched = "", true
	// Every key that moves is for the side that has the keys.
	line := func(by int) { m.scrollTo(m.position(len(m.detail())) + by) }
	move := func(rows, lines int) {
		if m.focused {
			line(lines)
		} else {
			m.move(rows)
		}
	}
	// Half a screen: of lines, or of rows, which are about three lines each.
	half, halfRows := max(m.detailHeight()/2, 1), max(m.bodyHeight()/6, 1)
	switch key {
	case "q":
		return m, tea.Quit
	case "up", "k":
		move(-1, -scrollStep)
	case "down", "j":
		move(1, scrollStep)
	case "u", "pgup", "ctrl+u":
		move(-halfRows, -half)
	case "d", "pgdown", "ctrl+d", " ":
		move(halfRows, half)
	case "t", "home":
		m.jumpToEnd(false)
	case "b", "G", "end":
		m.jumpToEnd(true)
	case "right", "l":
		m.selectTab((m.tab + 1) % len(tabNames))
		m.showPrompt()
	case "left", "h":
		m.selectTab((m.tab + len(tabNames) - 1) % len(tabNames))
		m.showPrompt()
	case "tab", "shift+tab":
		m.switchSides()
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		m.goToSection(int(key[0] - '0'))
	case "enter":
		if m.onGroup != "" {
			m.toggle(m.onGroup)
		} else {
			m.switchSides()
		}
	case "f":
		if m.full {
			m.full = false
		} else if m.focus(); m.focused {
			m.full = true
		}
	case "esc": // clears a search first, if there is one
		if m.query != "" {
			m.query, m.match = "", -1
		} else {
			m.unfocus()
		}
	case "c":
		if m.first != nil {
			m.status = "tool calls can be shown once loading ends"
		} else if m.tab == tabTranscript && m.onGroup == "" {
			m.showTools = !m.showTools
			m.reset()
		}
	case "[", "]":
		if m.focused && m.tab == tabTranscript {
			by := 1
			if key == "[" {
				by = -1
			}
			m.movePrompt(by)
		}
	case "/":
		m.typing, m.query, m.match = true, "", -1
	case "n":
		m.find(1)
	case "N":
		m.find(-1)
	case "r":
		load := m.refresh()
		return m, load
	case "g":
		m.byMachine = !m.byMachine
		m.regroup()
	case "?":
		m.keys, m.keyPage = true, 0
	case "a":
		m.menu, m.cursor = true, max(slices.Index(refreshRates, m.rate), 0)
	}
	return m, m.wantTools()
}

func (m *tuiModel) typeSearch(msg tea.KeyMsg) {
	switch msg.Type {
	case tea.KeyEsc:
		m.typing, m.query = false, ""
	case tea.KeyEnter:
		m.typing = false
		m.firstMatch()
	case tea.KeyBackspace:
		if r := []rune(m.query); len(r) > 0 {
			m.query = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		for _, r := range msg.Runes {
			if unicode.IsPrint(r) {
				m.query += string(r)
			}
		}
	}
}

// matches are the lines of the right side that hold the search, in any case.
func (m tuiModel) matches() []int {
	if m.query == "" {
		return nil
	}
	query := strings.ToLower(m.query)
	var found []int
	for i, line := range m.detail() {
		if strings.Contains(strings.ToLower(line.text), query) {
			found = append(found, i)
		}
	}
	return found
}

func (m *tuiModel) showMatch(line int) {
	m.match = line
	m.scrollTo(line - m.detailHeight()/2)
}

// firstMatch is the newest one in a transcript, which opens at its end, and else
// the first.
func (m *tuiModel) firstMatch() {
	found := m.matches()
	switch {
	case m.query == "":
	case len(found) == 0:
		m.status = "not found: " + m.query
	case m.tab == tabTranscript:
		m.showMatch(found[len(found)-1])
	default:
		m.showMatch(found[0])
	}
}

// find goes to the match after (1) or before (-1) the current one, and round.
func (m *tuiModel) find(direction int) {
	found := m.matches()
	if len(found) == 0 {
		if m.query != "" {
			m.status = "not found: " + m.query
		}
		return
	}
	i := 0
	if direction > 0 {
		for i < len(found) && found[i] <= m.match {
			i++
		}
	} else {
		i = len(found) - 1
		for i >= 0 && m.match >= 0 && found[i] >= m.match {
			i--
		}
	}
	m.showMatch(found[(i+len(found))%len(found)])
}

// toolsReader reads a conversation with its tool calls, which summary's doesn't
// have, from this machine or the one that listed the agent.
func toolsReader(ctx context.Context, format *gojq.Code) func(summary.Entry, []remote.Target) ([]summary.Message, error) {
	return func(e summary.Entry, targets []remote.Target) ([]summary.Message, error) {
		s := agent.Session{
			Host: e.Host, AgentCLI: e.AgentCLI, SessionID: e.SessionID, Transcript: e.Transcript,
		}
		traces := trace.ReadTraces([]agent.Session{s}, format, trace.TranscriptReader(ctx, targets, "", summary.TranscriptTimeout), func(int, trace.LiveTrace) {})
		messages := summary.Entries(traces)[0].Messages
		if traces[0].Error != "" { // what was read comes with it
			return messages, errors.New(traces[0].Error)
		}
		return messages, nil
	}
}

// Run is `agls tui`.
func Run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls tui", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(flags.Output(), Help) }
	allHosts := remote.AllHostsFlag(flags)
	host := remote.HostFlag(flags)
	expr := cli.FilterFlag(flags)
	timeout := remote.TimeoutFlag(flags)
	if err := cli.ParseFlags(flags, args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}
	if !cli.IsTerminal(stdout) || !cli.IsTerminal(os.Stdin) || os.Getenv("TERM") == "dumb" {
		return errors.New(`tui needs a terminal; "agls summary" prints the same agents`)
	}
	matching, err := cli.NewFilter(*expr)
	if err != nil {
		return err
	}
	format, err := summary.ConversationFormat()
	if err != nil {
		return err
	}
	withTools, err := cli.CompileJQ(toolsFilter)
	if err != nil {
		return err
	}

	if err := remote.ChooseHosts(flags, allHosts, stderr); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	query := summary.Query{
		AllHosts: *allHosts, Host: *host, Matching: matching, Format: format, Timeout: *timeout, Ctx: ctx,
	}

	m := newLoadingModel(time.Now(), os.Getenv("NO_COLOR") == "")
	var program *tea.Program
	// The screen is the program's, so warnings are kept for after it.
	var warnings bytes.Buffer
	var loads sync.WaitGroup
	var started atomic.Bool
	read := toolsReader(ctx, withTools)
	m.readTools = func(e summary.Entry, targets []remote.Target) ([]summary.Message, error) {
		loads.Add(1) // so that quitting waits for its ssh to stop
		defer loads.Done()
		return read(e, targets)
	}
	m.load = func() (summary.Result, error) {
		loads.Add(1)
		defer loads.Done()
		status := cli.StartProgress(io.Discard, "")
		defer status.Stop()
		q := query
		// Only the first load is shown as it goes; a later one replaces the list whole,
		// and until then only says which agents are being summarized.
		q.Watch = func(msg any) { program.Send(msg) }
		if !started.Swap(true) {
			status = cli.StartProgress(&warnings, "")
			status.Report = func(stage string, done, total int) { program.Send(stageMsg{stage, done, total}) }
			defer status.Stop()
		}
		return summary.Collect(q, status)
	}
	program = tea.NewProgram(m, tea.WithAltScreen(), tea.WithOutput(stdout))
	final, err := program.Run()
	// Stop claude and ssh, if still at work, and give the load a moment to save.
	cancel()
	done := make(chan struct{})
	go func() {
		loads.Wait()
		close(done)
	}()
	select {
	case <-done:
		_, _ = stderr.Write(warnings.Bytes())
	case <-time.After(2 * time.Second):
	}
	if err != nil {
		return err
	}
	if last, ok := final.(tuiModel); ok {
		return last.failed
	}
	return nil
}
