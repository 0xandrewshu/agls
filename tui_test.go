package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/itchyny/gojq"
)

var tuiNow = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

// tuiEntry is an invented agent. With asks, it waits for the user.
func tuiEntry(project, status string, messages []message, asks ...string) summaryEntry {
	e := summaryEntry{
		LiveTrace: LiveTrace{Host: localName, AgentCLI: "claude", SessionID: project, ProjectName: project, Status: status},
		messages:  messages,
		ai:        &aiSummary{Doing: "work on " + project, Effort: "quick"},
	}
	for _, ask := range asks {
		e.ai.Asks = append(e.ai.Asks, aiAsk{"decision", ask})
	}
	return e
}

func tuiFixture() tuiModel {
	var long []message
	for turn := 1; turn <= 30; turn++ {
		long = append(long, message{turn, "user", "prompt number " + strings.Repeat("x", turn), ""},
			message{turn, "agent", "reply\twith a tab, \x1b]0;a title\x07 and 漢字 " + strings.Repeat("word ", 40), ""})
	}
	waiting := tuiEntry("shop", "idle", long, "inline or queued")
	waiting.links = []link{{linkBlocker, "http://gad.example/plans/2026-01-02-login#blockers-B1"}}
	busy := tuiEntry("docs", "busy", []message{{1, "user", "fix the links", ""}, {1, "agent", "on it", ""}})
	return newTUIModel(summaryResult{entries: []summaryEntry{busy, waiting}}, tuiNow, true)
}

func press(t *testing.T, m tuiModel, keys ...string) tuiModel {
	t.Helper()
	named := map[string]tea.KeyType{
		"up": tea.KeyUp, "down": tea.KeyDown, "enter": tea.KeyEnter, "esc": tea.KeyEsc, "right": tea.KeyRight, "left": tea.KeyLeft, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab,
	}
	for _, key := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
		if kind, ok := named[key]; ok {
			msg = tea.KeyMsg{Type: kind}
		}
		next, _ := m.Update(msg)
		m = next.(tuiModel)
	}
	return m
}

func screen(m tuiModel) string { return ansi.Strip(m.View()) }

func selectedProject(m tuiModel) string {
	e, _ := m.current()
	return e.ProjectName
}

func TestTUIListsWaitingFirstAndMoves(t *testing.T) {
	m := tuiFixture()
	if got := selectedProject(m); got != "shop" {
		t.Fatalf("selected %q first, want the waiting one", got)
	}
	for _, want := range []string{"QUICK (1)", "▾ WORKING (2)", "Decision: inline or queued", "Last reply"} {
		if !strings.Contains(screen(m), want) {
			t.Errorf("screen lacks %q:\n%s", want, screen(m))
		}
	}
	if got := selectedProject(press(t, m, "down", "down")); got != "docs" {
		t.Errorf("after down, selected %q", got)
	}
}

// Every line has to fit, or the terminal wraps it and the screen scrolls.
func TestTUIFitsTheTerminal(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {80, 24}, {50, 12}, {20, 5}, {10, 2}} {
		for _, keys := range [][]string{nil, {"right"}, {"right", "right"}, {"right", "enter"}, {"3"}, {"3", "enter"}, {"a"}} {
			m := press(t, tuiFixture(), keys...)
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			lines := strings.Split(next.(tuiModel).View(), "\n")
			if len(lines) > size[1] {
				t.Errorf("%v %v: %d lines", size, keys, len(lines))
			}
			for _, line := range lines {
				if n := ansi.StringWidth(line); n > size[0] {
					t.Errorf("%v %v: %d columns: %q", size, keys, n, ansi.Strip(line))
				}
			}
		}
	}
}

func TestTUITranscriptOpensAtTheEndAndSearches(t *testing.T) {
	m := press(t, tuiFixture(), "right", "enter")
	if !strings.Contains(screen(m), strings.Repeat("x", 30)) {
		t.Fatalf("the newest prompt isn't shown:\n%s", screen(m))
	}
	if strings.Contains(m.View(), "\x1b]0;") || strings.Contains(m.View(), "\x07") {
		t.Error("a conversation's escape sequence got through")
	}
	end := m.position(len(m.detail()))
	m = press(t, m, "[", "[", "[", "[")
	if got := m.position(len(m.detail())); got >= end || !m.detail()[got].prompt {
		t.Errorf("[ went from line %d to %d, want an earlier prompt", end, got)
	}
	m = press(t, m, "/", "n", "u", "m", "b", "e", "r", "enter")
	found := m.matches()
	if m.match != found[len(found)-1] {
		t.Errorf("match at line %d, want the newest, %d", m.match, found[len(found)-1])
	}
	if m = press(t, m, "N"); m.match != found[len(found)-2] {
		t.Errorf("N went to line %d, want %d", m.match, found[len(found)-2])
	}
	if m = press(t, m, "n", "n"); m.match != found[0] {
		t.Errorf("n past the last went to line %d, want %d", m.match, found[0])
	}
	// q is part of a search, not quit, while typing one.
	if m = press(t, m, "/", "q"); m.query != "q" || !m.typing {
		t.Errorf("query %q, typing %t", m.query, m.typing)
	}
}

func TestTUILinksOpenAndShowTheirURL(t *testing.T) {
	m := press(t, tuiFixture(), "right", "right")
	url := "http://gad.example/plans/2026-01-02-login#blockers-B1"
	if !strings.Contains(m.View(), "\x1b]8;;"+url) {
		t.Error("no hyperlink")
	}
	for _, want := range []string{"login B1", url[:30]} {
		if !strings.Contains(screen(m), want) {
			t.Errorf("screen lacks %q:\n%s", want, screen(m))
		}
	}
}

func TestTUIReadsToolCallsOnlyWhenAsked(t *testing.T) {
	m := tuiFixture()
	reads := 0
	m.readTools = func(summaryEntry, []target) ([]message, error) {
		reads++
		return []message{{1, "user", "go", ""}, {1, "tool", "Read  a.go", ""}}, nil
	}
	m = press(t, m, "right")
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	m = next.(tuiModel)
	if cmd == nil || !strings.Contains(screen(m), "Reading tool calls") {
		t.Fatalf("c didn't start reading:\n%s", screen(m))
	}
	next, _ = m.Update(cmd())
	m = next.(tuiModel)
	if reads != 1 || !strings.Contains(screen(m), "Read a.go") {
		t.Errorf("%d reads:\n%s", reads, screen(m))
	}
	// Hidden and shown again, they are not read again.
	if m = press(t, m, "c", "c"); reads != 1 || !strings.Contains(screen(m), "Read a.go") {
		t.Errorf("%d reads:\n%s", reads, screen(m))
	}
}

func TestTUIRefreshKeepsTheSelectionAndReportsFailure(t *testing.T) {
	m := press(t, tuiFixture(), "down", "down")
	result := m.result
	next, _ := m.Update(loadedMsg{result: result, at: tuiNow})
	if got := selectedProject(next.(tuiModel)); got != "docs" {
		t.Errorf("after a refresh, selected %q", got)
	}
	next, _ = m.Update(loadedMsg{err: errors.New("no machine answered")})
	if got := screen(next.(tuiModel)); !strings.Contains(got, "refresh failed: no machine answered") || !strings.Contains(got, "docs") {
		t.Errorf("want the error over the old list:\n%s", got)
	}
}

// Commands and their output can hold secrets, so no tool call shows them.
func TestToolsFilterLeavesOutCommandsAndOutput(t *testing.T) {
	trace := strings.Join([]string{
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"run the tests"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Running them."},` +
			`{"type":"tool_use","name":"Bash","input":{"command":"TOKEN=hunter2 make test","description":"Run the tests"}},` +
			`{"type":"tool_use","name":"Bash","input":{"command":"echo hunter2"}},` +
			`{"type":"tool_use","name":"Read","input":{"file_path":"/work/api/main.go"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"hunter2"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"echo hunter2\"}"}}`,
		`{"type":"response_item","payload":{"type":"local_shell_call","action":{"command":["echo","hunter2"]}}}`,
	}, "\n")
	format, err := compileJQ(toolsFilter)
	if err != nil {
		t.Fatal(err)
	}
	read := func(Session) (io.Reader, error) { return strings.NewReader(trace), nil }
	traces := readTraces([]Session{{SessionID: "s", Transcript: "t"}}, format, read, func(int, LiveTrace) {})
	var got []string
	for _, m := range summaryEntries(traces)[0].messages {
		got = append(got, m.Role+": "+m.Text)
	}
	want := []string{
		"user: run the tests", "agent: Running them.", "tool: Bash  Run the tests", "tool: Bash",
		"tool: Read  /work/api/main.go", "tool: exec_command", "tool: shell",
	}
	if traces[0].Error != "" || !slices.Equal(got, want) {
		t.Errorf("error %q, got %q", traces[0].Error, got)
	}
}

func TestWrapKeepsIndents(t *testing.T) {
	got := wrap("1. one two three\n   A: four five six\n    code", 12)
	want := []string{"1. one two", "   three", "   A: four", "      five", "      six", "    code"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestTUIMarkdown(t *testing.T) {
	d := &detailWriter{width: 24, view: summaryView{colors: true}}
	d.markdown("", "", "", "## Head\n- **bold words that wrap onto more lines** and `a **b**`\n```text\n**as typed**\n```\n2 * 3 ** 4")
	var plain []string
	for _, line := range d.lines {
		plain = append(plain, line.text)
		// A style left open would run into the list on the next row.
		for _, pair := range [][2]string{{boldOn, boldOff}, {spanOn, spanOff}} {
			open := strings.LastIndex(line.shown, pair[0])
			if open >= 0 && open > max(strings.LastIndex(line.shown, pair[1]), strings.LastIndex(line.shown, "\x1b[0m")) {
				t.Errorf("style left open: %q", line.shown)
			}
		}
	}
	want := []string{"Head", "• bold words that wrap", "  onto more lines and a", "  **b**", "  **as typed**", "2 * 3 ** 4"}
	if !slices.Equal(plain, want) {
		t.Errorf("got %q", plain)
	}
}

func TestTUISummaryShowsOnlyTheFinalMessage(t *testing.T) {
	messages := []message{{1, "user", "go", ""}, {1, "agent", "a note on the way", ""}, {1, "agent", "the final answer", ""}}
	m := newTUIModel(summaryResult{entries: []summaryEntry{tuiEntry("api", "idle", messages)}}, tuiNow, false)
	m = press(t, m, "1", "down") // it needs nothing, a section that starts collapsed
	if got := screen(m); strings.Contains(got, "a note on the way") || !strings.Contains(got, "the final answer") {
		t.Errorf("screen:\n%s", got)
	}
	if got := screen(press(t, m, "right")); !strings.Contains(got, "a note on the way") {
		t.Errorf("the transcript lacks a message:\n%s", got)
	}
}

func TestTUIAutoRefresh(t *testing.T) {
	m := tuiFixture()
	loads := 0
	m.load = func() (summaryResult, error) { loads++; return m.result, nil }
	if !strings.Contains(screen(m), "auto: off") {
		t.Fatalf("not off at the start:\n%s", screen(m))
	}
	m = press(t, m, "a")
	if got := screen(m); !strings.Contains(got, "every 60m") || !strings.Contains(got, "Auto-refresh") {
		t.Fatalf("no choices:\n%s", got)
	}
	// Up and down are the menu's while it is open.
	m = press(t, m, "down", "down", "enter")
	if m.rate != 2 || m.menu || selectedProject(m) != "shop" {
		t.Fatalf("rate %d, menu %t, selected %q", m.rate, m.menu, selectedProject(m))
	}
	next, cmd := m.Update(autoMsg{m.timer})
	if m = next.(tuiModel); !m.loading || cmd == nil {
		t.Errorf("the timer didn't start a refresh")
	}
	// A timer from before the rate was last chosen does nothing, even with
	// auto-refresh still on.
	m.loading = false
	old := m.timer
	m = press(t, m, "a", "down", "enter")
	if m.rate == 0 || m.timer == old {
		t.Fatalf("rate %d, timer %d", m.rate, m.timer)
	}
	if next, cmd = m.Update(autoMsg{old}); next.(tuiModel).loading || cmd != nil {
		t.Errorf("an old timer started a refresh")
	}
	if next, cmd = m.Update(autoMsg{m.timer}); !next.(tuiModel).loading || cmd == nil {
		t.Errorf("the current timer didn't start a refresh")
	}
	m = press(t, m, "a", "up", "up", "up", "enter")
	if m.rate != 0 {
		t.Fatalf("rate %d, want off", m.rate)
	}
	if next, cmd = m.Update(autoMsg{m.timer - 1}); next.(tuiModel).loading || cmd != nil {
		t.Errorf("an old timer started a refresh")
	}
	if m = press(t, m, "a", "esc"); m.menu || loads != 0 {
		t.Errorf("menu %t, %d loads", m.menu, loads)
	}
}

func send(t *testing.T, m tuiModel, msgs ...tea.Msg) tuiModel {
	t.Helper()
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		m = next.(tuiModel)
		for _, line := range strings.Split(m.View(), "\n") {
			if n := ansi.StringWidth(line); n > m.width {
				t.Errorf("%T: %d columns: %q", msg, n, ansi.Strip(line))
			}
		}
	}
	return m
}

func wantOnScreen(t *testing.T, m tuiModel, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(screen(m), text) {
			t.Errorf("screen lacks %q:\n%s", text, screen(m))
		}
	}
}

func TestTUIFirstLoad(t *testing.T) {
	unread := func(project, host string) summaryEntry {
		return summaryEntry{LiveTrace: LiveTrace{Host: host, SessionID: project, ProjectName: project, Status: "idle"}}
	}
	read := func(e summaryEntry) summaryEntry {
		e.messages = []message{{1, "user", "go", ""}, {1, "agent", "said by " + e.ProjectName, ""}}
		return e
	}
	m := newLoadingModel(tuiNow, true)
	m.width = 120
	wantOnScreen(t, m, "finding agents", "Finding agents", "q quits", "loading")

	m = send(t, m, askingMsg{[]string{localName, "buildbox"}})
	wantOnScreen(t, m, "asking…", "0/2")
	m = send(t, m, answeredMsg{hostStatus{Name: localName, OK: true}, []summaryEntry{unread("shop", localName), unread("docs", localName)}})
	wantOnScreen(t, m, "▾ FOUND", "reading…", "asking buildbox", "Reading its conversation")

	m = send(t, m, stageMsg{"Reading conversations", 1, 2}, readMsg{read(unread("shop", localName))})
	wantOnScreen(t, m, "reading conversations", "1/2", "said by shop")

	// Tool calls need the machines, which only the end of the load says.
	m = press(t, m, "right", "c")
	if m.showTools {
		t.Error("tool calls shown while loading")
	}
	m = press(t, m, "left", "down", "down")
	if got := selectedProject(m); got != "docs" {
		t.Fatalf("selected %q", got)
	}

	shop := read(unread("shop", localName))
	shop.ai = &aiSummary{Doing: "shop", Asks: []aiAsk{{"run", "it"}}}
	m = send(t, m, summarizedMsg{[]summaryEntry{shop, read(unread("docs", localName))}})
	wantOnScreen(t, m, "▾ QUICK (1)", "▾ SUMMARIZING", "1 to summarize")
	if got := selectedProject(m); got != "docs" {
		t.Errorf("an arriving summary moved the selection to %q", got)
	}

	m = send(t, m, loadedMsg{result: summaryResult{entries: []summaryEntry{shop}}, at: tuiNow})
	if m.first != nil || m.loading || strings.Contains(screen(m), "SUMMARIZING") {
		t.Errorf("still loading:\n%s", screen(m))
	}
}

func TestTUIFirstLoadFailureQuits(t *testing.T) {
	next, cmd := newLoadingModel(tuiNow, false).Update(loadedMsg{err: errors.New("no machine answered")})
	if next.(tuiModel).failed == nil || cmd == nil {
		t.Fatal("want the program to end with the error")
	}
	if _, quits := cmd().(tea.QuitMsg); !quits {
		t.Error("the command doesn't quit")
	}
}

func TestTUIProgressIsAtTheTopRight(t *testing.T) {
	for _, width := range []int{140, 80} {
		m := send(t, newLoadingModel(tuiNow, true), tea.WindowSizeMsg{Width: width, Height: 20},
			stageMsg{"Summarizing with claude", 2, 6})
		top, _, _ := strings.Cut(screen(m), "\n")
		if !strings.HasPrefix(top, "agls") || !strings.HasSuffix(top, "2/6  0s") {
			t.Errorf("%d columns: %q", width, top)
		}
	}
}

func TestTUIAgeIsAtTheTopRight(t *testing.T) {
	m := send(t, tuiFixture(), tea.WindowSizeMsg{Width: 80, Height: 20})
	top, _, _ := strings.Cut(screen(m), "\n")
	if !strings.HasPrefix(top, "agls") || !strings.HasSuffix(top, "updated 0s ago") || strings.Contains(screen(m), "Updated:") {
		t.Errorf("screen:\n%s", screen(m))
	}
}

func TestTUISections(t *testing.T) {
	quick := tuiEntry("shop", "idle", []message{{1, "user", "go", ""}, {1, "agent", "done", ""}}, "pick one")
	busy := tuiEntry("docs", "busy", []message{{1, "user", "go", ""}, {1, "agent", "on it", ""}})
	done := tuiEntry("web", "idle", []message{{1, "user", "go", ""}, {1, "agent", "released", ""}})
	done.Status = "done"
	done.ai = &aiSummary{Doing: "release"}
	result := summaryResult{entries: []summaryEntry{done, busy, quick}}
	m := newTUIModel(result, tuiNow, true)
	wantOnScreen(t, m, "▾ QUICK (1)", "▾ WORKING (2)", "▸ NOTHING NEEDED (3)", "? hotkeys", "1 agent")
	if strings.Contains(screen(m), "web local") || selectedProject(m) != "shop" {
		t.Errorf("selected %q:\n%s", selectedProject(m), screen(m))
	}

	// The titles are among what up and down go through.
	if up := press(t, m, "up"); up.onGroup != groupQuick {
		t.Errorf("up from the first agent: %q", up.onGroup)
	}
	if down := press(t, m, "down"); down.onGroup != groupWorking {
		t.Errorf("down from the last of a section: %q", down.onGroup)
	}

	m = press(t, m, "3")
	wantOnScreen(t, m, "NOTHING NEEDED · 1 agent", "release", "enter opens this section · 3 does too")
	m = press(t, m, "3")
	wantOnScreen(t, m, "▾ NOTHING NEEDED (3)", "enter collapses")
	if got := selectedProject(press(t, m, "down")); got != "web" {
		t.Errorf("first of the opened section: %q", got)
	}
	if closed := press(t, m, "enter"); !closed.closed[groupNothing] {
		t.Error("enter didn't collapse")
	}

	// A number past the last goes to the last, and tabs keep their keys.
	if last := press(t, newTUIModel(result, tuiNow, true), "9"); last.onGroup != groupNothing || last.tab != tabSummary {
		t.Errorf("after 9: %q, tab %d", last.onGroup, last.tab)
	}

	// A refresh keeps the cursor on the title.
	next, _ := m.Update(loadedMsg{result: result, at: tuiNow})
	if got := next.(tuiModel).onGroup; got != groupNothing {
		t.Errorf("after a refresh: %q", got)
	}

	// From full screen, a number goes back to the list.
	if back := press(t, newTUIModel(result, tuiNow, false), "enter", "2"); back.full || back.onGroup != groupWorking {
		t.Errorf("full %t, on %q", back.full, back.onGroup)
	}
}

func TestTUIGroupsByMachine(t *testing.T) {
	msgs := []message{{1, "user", "go", ""}, {1, "agent", "done", ""}}
	here := tuiEntry("docs", "busy", msgs)
	away := tuiEntry("shop", "idle", msgs, "pick one")
	away.Host = "buildbox"
	rest := tuiEntry("web", "idle", msgs)
	rest.Host, rest.Status = "buildbox", "done"
	rest.ai = &aiSummary{Doing: "release"}
	m := newTUIModel(summaryResult{entries: []summaryEntry{rest, away, here}}, tuiNow, true)

	m = press(t, m, "g")
	wantOnScreen(t, m, "▾ local (1)", "▾ buildbox (2)", "docs working", "shop quick", "web nothing needed", "g by need")
	if got := selectedProject(m); got != "shop" {
		t.Errorf("switching moved the cursor to %q", got)
	}
	// This machine comes first, and a machine's agents go by what they need.
	if got := []string{m.agents[0].ProjectName, m.agents[1].ProjectName, m.agents[2].ProjectName}; !slices.Equal(got, []string{"docs", "shop", "web"}) {
		t.Errorf("order %q", got)
	}

	m = press(t, m, "2")
	wantOnScreen(t, m, "buildbox · 2 agents", "enter collapses this section · 2 does too")
	m = press(t, m, "2")
	wantOnScreen(t, m, "▸ buildbox (2)")

	// Back by need: the sections collapsed there are as they were.
	m = press(t, m, "g")
	wantOnScreen(t, m, "▾ QUICK (1)", "▸ NOTHING NEEDED (3)", "g by machine")
	// With the cursor elsewhere, the machine's stays collapsed.
	if m = press(t, m, "2", "down", "g"); !m.closed[machineMark+"buildbox"] {
		t.Error("the machine's section opened again")
	}
}

func TestTUITranscriptPromptsHaveABackground(t *testing.T) {
	messages := []message{{1, "user", "do **this**\n\nand that", ""}, {1, "agent", "done", ""}}
	m := newTUIModel(summaryResult{entries: []summaryEntry{tuiEntry("api", "busy", messages)}}, tuiNow, true)
	m = press(t, m, "right")
	for _, line := range m.detail() {
		painted := strings.HasPrefix(line.shown, "\x1b["+stripColor+"m")
		if prompt := !strings.Contains(line.text, "done") && line.text != ""; prompt && !painted {
			t.Errorf("no background: %q", line.shown)
		} else if strings.Contains(line.text, "done") && painted {
			t.Errorf("a reply has a background: %q", line.shown)
		}
	}
}

func TestTUIFocusMovesThroughPrompts(t *testing.T) {
	m := press(t, tuiFixture(), "right", "enter")
	current := func(m tuiModel) string {
		for _, line := range m.detail() {
			if strings.HasPrefix(line.text, "▌you") {
				return strings.TrimSpace(strings.TrimPrefix(line.text, "▌you"))
			}
		}
		return ""
	}
	prompt := func(turn int) string { return "prompt number " + strings.Repeat("x", turn) }
	if !m.focused || current(m) != prompt(30) {
		t.Fatalf("focused %t on %q", m.focused, current(m))
	}
	wantOnScreen(t, m, "▌you   "+prompt(30), "↑↓ scroll", "[ ] prompts", "enter back", "? hotkeys")

	m = press(t, m, "[", "[")
	if got := current(m); got != prompt(28) || selectedProject(m) != "shop" {
		t.Errorf("on %q of %q", got, selectedProject(m))
	}
	wantOnScreen(t, m, "▌you   "+prompt(28))
	if got := current(press(t, m, "]", "]", "]")); got != prompt(30) {
		t.Errorf("past the newest: %q", got)
	}
	if scrolled := press(t, m, "up"); scrolled.position(len(scrolled.detail())) != m.position(len(m.detail()))-scrollStep {
		t.Error("up didn't scroll a line")
	}

	// enter goes back, and up and down are the list's again.
	m = press(t, m, "enter")
	if m.focused || current(m) != "" {
		t.Fatalf("still focused on %q", current(m))
	}
	if got := selectedProject(press(t, m, "down", "down")); got != "docs" {
		t.Errorf("down moved to %q", got)
	}

	// f is full screen, which a section's number leaves.
	if m = press(t, m, "f"); !m.full || !m.focused {
		t.Fatal("f isn't full screen")
	}
	if m = press(t, m, "1"); m.full || m.focused {
		t.Error("a number left the keys on the right")
	}
}

func TestTUIArrowsSwitchTabsAndQuestionMarkListsKeys(t *testing.T) {
	m := press(t, tuiFixture(), "right")
	if m.tab != tabTranscript || m.focused {
		t.Fatalf("tab %d, focused %t", m.tab, m.focused)
	}
	m = press(t, m, "enter", "right", "left", "left")
	if m.tab != tabSummary || !m.focused {
		t.Errorf("tab %d, focused %t", m.tab, m.focused)
	}
	m = press(t, m, "?")
	wantOnScreen(t, m, "╭─ Hotkeys", "any key closes", "group by machine or need")
	wide := send(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	wantOnScreen(t, wide, "Move", "List", "Search", "Right side", "App", "quit", "any key closes")
	// The key that closes it does nothing else.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if m = next.(tuiModel); m.keys || cmd != nil || strings.Contains(screen(m), "any key closes") {
		t.Errorf("open %t, command %t", m.keys, cmd != nil)
	}
}

func TestTUITopAndBottom(t *testing.T) {
	m := press(t, tuiFixture(), "b")
	if got := selectedProject(m); got != "docs" {
		t.Errorf("b on the list selected %q", got)
	}
	if m = press(t, m, "t"); m.onGroup != groupQuick {
		t.Errorf("t on the list: title %q", m.onGroup)
	}
	// On the right side, they scroll it and take the cursor along.
	m = press(t, tuiFixture(), "right", "enter", "t")
	if m.position(len(m.detail())) != 0 || m.back != 29 {
		t.Errorf("t: line %d, prompt %d back", m.position(len(m.detail())), m.back)
	}
	if m = press(t, m, "b"); m.position(len(m.detail())) != len(m.detail())-m.detailHeight() || m.back != 0 {
		t.Errorf("b: line %d, prompt %d back", m.position(len(m.detail())), m.back)
	}
}

func TestTUIMessagesShowTheirTimeAndUseTheWholeWidth(t *testing.T) {
	today := tuiNow.Add(-time.Minute).Format(time.RFC3339Nano)
	before := tuiNow.AddDate(0, 0, -3).Format(time.RFC3339Nano)
	messages := []message{
		{Turn: 1, Role: "user", Text: strings.Repeat("word ", 80), At: before},
		{Turn: 1, Role: "agent", Text: "done", At: today},
	}
	m := newTUIModel(summaryResult{entries: []summaryEntry{tuiEntry("api", "busy", messages)}}, tuiNow, true)
	m = send(t, m, tea.WindowSizeMsg{Width: 220, Height: 30})
	m = press(t, m, "right")
	wantOnScreen(t, m, stamp(before, tuiNow), stamp(today, tuiNow))
	var widest int
	for _, line := range m.detail() {
		widest = max(widest, ansi.StringWidth(line.text))
	}
	if widest != m.detailWidth() {
		t.Errorf("the widest line is %d of %d columns", widest, m.detailWidth())
	}
	if got := excerpt(messages); got[0].At != "" || got[1].At != "" {
		t.Error("the model gets the times")
	}
}

func TestTimesAreReadFromTranscripts(t *testing.T) {
	const transcript = `{"type":"user","origin":{"kind":"human"},"timestamp":"2026-01-02T03:04:05.000Z","message":{"content":"go"}}`
	format, err := conversationFormat()
	if err != nil {
		t.Fatal(err)
	}
	withTools, err := compileJQ(toolsFilter)
	if err != nil {
		t.Fatal(err)
	}
	read := func(Session) (io.Reader, error) { return strings.NewReader(transcript + "\n"), nil }
	for _, code := range []*gojq.Code{format, withTools} {
		traces := readTraces([]Session{{SessionID: "s", Transcript: "t"}}, code, read, func(int, LiveTrace) {})
		if got := summaryEntries(traces)[0].messages; len(got) != 1 || got[0].At != "2026-01-02T03:04:05.000Z" {
			t.Errorf("got %+v", got)
		}
	}
}

// A message can be nothing but a fence, which prints no lines.
func TestTUIMessageThatPrintsNothing(t *testing.T) {
	messages := []message{{1, "user", "```", ""}, {1, "agent", "```", ""}}
	m := newTUIModel(summaryResult{entries: []summaryEntry{tuiEntry("api", "busy", messages)}}, tuiNow, true)
	m = press(t, m, "right")
	wantOnScreen(t, m, "you")
	press(t, m, "enter", "[", "right", "right")
}

func TestMarkdownClosesAFenceOnlyWithItsOwn(t *testing.T) {
	d := &detailWriter{width: 60, view: summaryView{now: tuiNow}}
	d.markdown("", "", "", "````\n```\n**kept**\n``` not the end\n````\nafter **bold**")
	var got []string
	for _, line := range d.lines {
		got = append(got, strings.TrimSpace(line.text))
	}
	if want := []string{"```", "**kept**", "``` not the end", "after bold"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestTUIShowsWhatItCouldReadOfToolCalls(t *testing.T) {
	m := tuiFixture()
	m.readTools = func(summaryEntry, []target) ([]message, error) {
		return []message{{1, "tool", "Read  a.go", ""}}, errors.New("skipped 1 unreadable line(s)")
	}
	next, cmd := press(t, m, "right").Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	next, _ = next.Update(cmd())
	m = next.(tuiModel)
	m = press(t, m, "enter", "t")
	wantOnScreen(t, m, "may be missing", "Read a.go")
}

func TestQuittingStopsSSH(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newSSHRunner(ctx, time.Minute)(target{Name: "box", Dest: "me@box.example"}, "true"); err == nil {
		t.Error("ssh ran after the query was cancelled")
	}
}

func TestTUIKeysActOnTheLitSide(t *testing.T) {
	m := press(t, tuiFixture(), "tab")
	if !m.focused {
		t.Fatal("tab didn't light the right side")
	}
	// Moving scrolls there, and leaves the selection alone.
	m = press(t, m, "right", "t", "j")
	if m.position(len(m.detail())) != scrollStep || selectedProject(m) != "shop" {
		t.Errorf("line %d of %q", m.position(len(m.detail())), selectedProject(m))
	}
	if m = press(t, m, "d"); m.position(len(m.detail())) != scrollStep+m.detailHeight()/2 {
		t.Errorf("d: line %d", m.position(len(m.detail())))
	}
	strip := func(m tuiModel) string {
		for _, line := range strings.Split(m.View(), "\n") {
			if strings.Contains(ansi.Strip(line), "Transcript") {
				_, right, _ := strings.Cut(line, "│") // without the list's row
				return right
			}
		}
		return ""
	}
	if !strings.Contains(strip(m), litColor) {
		t.Errorf("the tabs aren't lit: %q", strip(m))
	}
	// esc clears a search first, and then goes back.
	m = press(t, m, "/", "p", "enter", "esc")
	if !m.focused || m.query != "" {
		t.Fatalf("focused %t, query %q", m.focused, m.query)
	}
	if m = press(t, m, "esc"); m.focused || !strings.Contains(strip(m), dimRow) {
		t.Errorf("esc didn't go back: %q", strip(m))
	}
	// In the list, d moves the selection and leaves [ and ] alone.
	if got := selectedProject(press(t, m, "[", "d", "d", "d")); got != "docs" {
		t.Errorf("d in the list selected %q", got)
	}
}

func TestTUIAgesAdvanceBetweenRefreshes(t *testing.T) {
	m := tuiFixture()
	later := tuiNow.Add(3 * time.Hour)
	m.setClock(later)
	if !m.view.now.Equal(later) {
		t.Error("the ages' clock didn't move")
	}
	if next, _ := m.Update(tickMsg{}); !next.(tuiModel).view.now.Equal(next.(tuiModel).now) {
		t.Error("a tick left the two clocks apart")
	}
}

func TestMarkdownKeepsInlineTripleBackquotes(t *testing.T) {
	d := &detailWriter{width: 60, view: summaryView{now: tuiNow}}
	d.markdown("", "", "", "```literal```\nafter **bold**")
	if len(d.lines) != 2 || !strings.Contains(d.lines[0].text, "literal") || strings.TrimSpace(d.lines[1].text) != "after bold" {
		t.Errorf("got %+v", d.lines)
	}
}

func TestTUIHotkeysPageOnAShortTerminal(t *testing.T) {
	m := send(t, tuiFixture(), tea.WindowSizeMsg{Width: 80, Height: 24})
	m = press(t, m, "?")
	seen := screen(m)
	for range m.hotkeyPages() - 1 {
		m = press(t, m, " ")
		seen += screen(m)
	}
	for _, want := range []string{"Move", "List", "Search", "Right side", "App", "quit", "other keys close"} {
		if !strings.Contains(seen, want) {
			t.Errorf("no page shows %q", want)
		}
	}
	if m = press(t, m, "x"); m.keys {
		t.Error("still open")
	}
}

func TestTUIRefreshThatChangesTheAgentHidesToolCalls(t *testing.T) {
	m := press(t, tuiFixture(), "right", "c")
	same := m.result
	if m = send(t, m, loadedMsg{result: same, at: tuiNow}); !m.showTools {
		t.Fatal("a refresh with the same agent hid them")
	}
	var others []summaryEntry
	for _, e := range same.entries {
		if e.ProjectName != selectedProject(m) {
			others = append(others, e)
		}
	}
	same.entries = others
	if m = send(t, m, loadedMsg{result: same, at: tuiNow}); m.showTools {
		t.Error("they stayed on for an agent nobody moved to")
	}
}
