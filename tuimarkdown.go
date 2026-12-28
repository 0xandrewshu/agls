package main

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// The styles of markdown in a line, each with what ends only that one, so that
// the rest of the line keeps its own.
const (
	boldOn, boldOff = "\x1b[1m", "\x1b[22m"
	spanOn, spanOff = "\x1b[38;5;116m", "\x1b[39m"

	codeBlockColor = "38;5;187;48;5;236"
)

var (
	// Inline code comes first at any one place, so that ** inside it stays.
	spanPattern = regexp.MustCompile("`[^`]+`|\\*\\*[^*]+\\*\\*")
	headPattern = regexp.MustCompile(`^#{1,6} +`)
	itemPattern = regexp.MustCompile(`^( *)[-*] +`)
)

// styleSpans replaces the markers of bold and inline code with styles, or drops
// them without colors.
func styleSpans(line string, colors bool) string {
	return spanPattern.ReplaceAllStringFunc(line, func(span string) string {
		on, off, mark := spanOn, spanOff, 1
		if strings.HasPrefix(span, "**") {
			on, off, mark = boldOn, boldOff, 2
		}
		inner := span[mark : len(span)-mark]
		if mark == 2 {
			inner = styleSpans(inner, colors)
		}
		if !colors {
			return inner
		}
		return on + inner + off
	})
}

// closeSpans ends the styles left open on each wrapped line and starts them
// again on the next, so that none runs on into the rest of the screen.
func closeSpans(lines []string) []string {
	bold, span := false, false
	for i, line := range lines {
		prefix := ""
		if bold {
			prefix += boldOn
		}
		if span {
			prefix += spanOn
		}
		open := func(was bool, on, off string) bool {
			a, b := strings.LastIndex(line, on), strings.LastIndex(line, off)
			if a < 0 && b < 0 {
				return was
			}
			return a > b
		}
		bold, span = open(bold, boldOn, boldOff), open(span, spanOn, spanOff)
		suffix := ""
		if span {
			suffix += spanOff
		}
		if bold {
			suffix += boldOff
		}
		lines[i] = prefix + line + suffix
	}
	return lines
}

// markdown writes a message's text after a label, with the parts of markdown
// that agents use most: headings, lists, bold, inline code and code blocks.
// Anything else stays as typed.
func (d *detailWriter) markdown(label, labelColor, textColor, text string) {
	indent := ansi.StringWidth(label)
	width := max(d.width-indent, 1)
	rest := strings.Repeat(" ", indent)
	first := true
	add := func(plain, shown string) {
		before, shownBefore := rest, rest
		if first {
			before, shownBefore, first = label, d.view.color(labelColor, label), false
		}
		d.lines = append(d.lines, detailLine{text: before + plain, shown: shownBefore + shown})
	}
	fence := 0 // the backquotes that opened the code block, or 0 outside one
	start := len(d.lines)
	for _, line := range strings.Split(clean(text), "\n") {
		trimmed := strings.TrimSpace(line)
		ticks := len(trimmed) - len(strings.TrimLeft(trimmed, "`"))
		switch {
		// A backquote later on the line makes it inline code, not a fence.
		case fence == 0 && ticks >= 3 && !strings.Contains(trimmed[ticks:], "`"):
			fence = ticks
			continue
		// Only as long a run, with nothing after it, closes the block.
		case fence > 0 && ticks >= fence && ticks == len(trimmed):
			fence = 0
			continue
		}
		if fence > 0 {
			for _, part := range strings.Split(ansi.Hardwrap(line, max(width-4, 1), true), "\n") {
				part = "  " + part
				add(part, d.view.color(codeBlockColor, fit(part, width)))
			}
			continue
		}
		color := textColor
		if head := headPattern.FindString(line); head != "" {
			line, color = line[len(head):], "1"
		}
		line = itemPattern.ReplaceAllString(line, "${1}• ")
		for _, part := range closeSpans(wrap(styleSpans(line, d.view.colors), width)) {
			add(ansi.Strip(part), d.view.color(color, part))
		}
	}
	// A message of only fences still has its line, for its label and the cursor.
	if len(d.lines) == start {
		add("", "")
	}
}
