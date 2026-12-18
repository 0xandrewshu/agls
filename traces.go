package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/itchyny/gojq"
)

const (
	formatSyntax = "[-k,--jq-output-filter-key KEY[,ADDON...] | -o,--trace-output-jq EXPR]"
	tracesSyntax = "agls traces [-a,--all-hosts | -H,--host HOST] " + formatSyntax + " [SESSION-ID]"
)

const tracesUsage = "Usage: " + tracesSyntax + `

Print a session's trace (transcript) file. Without an ID, print that of the
agent running in the current directory.

  -a, --all-hosts
      if the session isn't on this machine, look for it on the others; needs a
      session ID
  -H, --host
      the machine the session is on, as "agls sessions -a" names it; needs a
      session ID
  -k, --jq-output-filter-key
      format the trace with a ready-made filter, then any addons, such as
      full_agents,last_10,format_shell; "agls jq" lists the keys
  -o, --trace-output-jq
      format the trace with your own jq expression. Its input is the list of all
      the file's JSON lines; strings it outputs are printed as text, other values
      as JSON`

// traceFormat holds the flags that choose what to show of a transcript.
type traceFormat struct {
	flags     *flag.FlagSet
	key, expr *string
}

func traceFormatFlags(flags *flag.FlagSet) traceFormat {
	expr := flags.String("trace-output-jq", "", "format the trace with a jq expression")
	flags.StringVar(expr, "o", "", "short for --trace-output-jq")
	key := flags.String("jq-output-filter-key", "", "format the trace with a ready-made filter")
	flags.StringVar(key, "k", "", "short for --jq-output-filter-key")
	return traceFormat{flags: flags, key: key, expr: expr}
}

// compile returns the expression the parsed flags ask for, or else the fallback
// chain of filter keys. It returns nil if there is neither.
func (f traceFormat) compile(fallback string) (*gojq.Code, error) {
	// Visit sees only the flags given, so `-k ""` is an unknown key rather than
	// no flag at all.
	keyGiven := false
	f.flags.Visit(func(g *flag.Flag) { keyGiven = keyGiven || g.Name == "k" || g.Name == "jq-output-filter-key" })
	script, chain := *f.expr, fallback
	if keyGiven {
		if script != "" {
			return nil, errors.New("use --jq-output-filter-key or --trace-output-jq, not both")
		}
		chain = *f.key
	}
	if keyGiven || script == "" && fallback != "" {
		var err error
		if script, err = chainScript(parseRecipes(traceRecipes), chain); err != nil {
			return nil, err
		}
	}
	if script == "" {
		return nil, nil
	}
	return compileJQ(script)
}

func traces(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls traces", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, tracesUsage) }
	output := traceFormatFlags(flags)
	host := flags.String("host", localName, "the machine the session is on")
	flags.StringVar(host, "H", localName, "short for --host")
	allHosts := allHostsFlag(flags)
	ids, err := parseInterleaved(flags, args)
	if err != nil {
		return err
	}
	if len(ids) > 1 {
		return errors.New("traces takes at most one session ID")
	}
	format, err := output.compile("")
	if err != nil {
		return err
	}
	var id string
	if len(ids) == 1 {
		id = ids[0]
	}
	if *allHosts {
		if *host != localName {
			return errors.New("use --all-hosts or --host, not both")
		}
		if id == "" {
			return errors.New("--all-hosts needs a session ID (see `agls sessions -a`)")
		}
		if _, err := findTrace(id); err != nil {
			if !isPlainID(id) {
				return err
			}
			if *host, err = findHost(id, newSSHRunner(defaultTimeout), stderr); err != nil {
				return err
			}
		}
	}
	if *host != localName {
		if id == "" {
			return errors.New("--host needs a session ID (see `agls sessions -a`)")
		}
		if format == nil {
			return copyRemoteTrace(*host, id, stdout, stderr)
		}
		// Fetched whole first, so a failed copy prints no half-formatted result.
		var trace bytes.Buffer
		if err := copyRemoteTrace(*host, id, &trace, stderr); err != nil {
			return err
		}
		return formatTrace(stdout, stderr, &trace, format)
	}
	path, err := findTrace(id)
	if err != nil {
		return err
	}
	f, err := os.Open(path) //nolint:gosec // G304: a session file found in the agents' own state
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // read-only file: nothing to lose
	if format == nil {
		_, err = io.Copy(stdout, f)
		return err
	}
	return formatTrace(stdout, stderr, f, format)
}

// parseBatchBytes is how much of a trace one goroutine parses at a time: enough
// to outweigh starting it, yet small enough to spread a trace over the cores.
const parseBatchBytes = 256 << 10

// entryBatch is a run of consecutive lines and, once parsed, their JSON values.
type entryBatch struct {
	lines      [][]byte
	entries    []any
	unreadable int
}

func (b *entryBatch) parse() {
	for _, line := range b.lines {
		var entry any
		switch {
		case len(bytes.TrimSpace(line)) == 0:
		case json.Unmarshal(line, &entry) == nil:
			b.entries = append(b.entries, entry)
		case line[len(line)-1] == '\n': // an unfinished last line is still being written
			b.unreadable++
		}
	}
	b.lines = nil // the text is no longer needed, and traces can be large
}

// parseEntries parses a trace's lines on all cores, as that is most of the work
// of formatting one, and returns them in order. unreadable counts the lines that
// weren't JSON.
func parseEntries(trace io.Reader) (entries []any, unreadable int, err error) {
	var batches []*entryBatch
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))
	lines := bufio.NewReader(trace)
	for err == nil {
		batch := &entryBatch{}
		for size := 0; size < parseBatchBytes && err == nil; {
			var line []byte
			line, err = lines.ReadBytes('\n')
			batch.lines = append(batch.lines, line)
			size += len(line)
		}
		batches = append(batches, batch)
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			batch.parse()
		}()
	}
	wg.Wait()
	entries = []any{}
	for _, b := range batches {
		entries = append(entries, b.entries...)
		unreadable += b.unreadable
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return entries, unreadable, err
}

// evalTrace runs the expression once over all of a trace's entries, so it can
// relate one line to another, such as the replies between two prompts. Each
// result goes to emit. It returns how many lines weren't JSON.
func evalTrace(trace io.Reader, format *gojq.Code, emit func(any) error) (unreadable int, err error) {
	entries, unreadable, err := parseEntries(trace)
	if err != nil {
		return unreadable, err
	}

	results := format.Run(entries)
	for {
		v, more := results.Next()
		if !more {
			return unreadable, nil
		}
		if err, failed := v.(error); failed {
			var halt *gojq.HaltError
			if errors.As(err, &halt) && halt.Value() == nil {
				return unreadable, nil
			}
			return unreadable, fmt.Errorf("jq: %w", err)
		}
		if err := emit(v); err != nil {
			return unreadable, err
		}
	}
}

// formatTrace prints the expression's results: strings as text, others as JSON.
func formatTrace(stdout, stderr io.Writer, trace io.Reader, format *gojq.Code) error {
	unreadable, err := evalTrace(trace, format, func(v any) error {
		text, isText := v.(string)
		if isText {
			text = printable(text)
		} else {
			data, err := gojq.Marshal(v)
			if err != nil {
				return err
			}
			text = escapeC1(string(data))
		}
		_, err := fmt.Fprintln(stdout, text)
		return err
	})
	if unreadable > 0 {
		_, _ = fmt.Fprintf(stderr, "agls: warning: skipped %d unreadable line(s)\n", unreadable)
	}
	return err
}

// harmlessCodes matches the only escape sequences let through to the terminal:
// colors and text styles, and filling the rest of the line with the background.
var harmlessCodes = regexp.MustCompile(`\x1b\[(?:[0-9;]*m|K)`)

// printable replaces control characters other than newline and tab, so text from
// a conversation or a tool can't move the cursor, set the window title and so
// on. An expression can still use harmlessCodes, as format_shell does.
func printable(s string) string {
	var out strings.Builder
	for {
		code := harmlessCodes.FindStringIndex(s)
		if code == nil {
			out.WriteString(replaceControls(s))
			return out.String()
		}
		out.WriteString(replaceControls(s[:code[0]]))
		out.WriteString(s[code[0]:code[1]])
		s = s[code[1]:]
	}
}

func replaceControls(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (r < 0x20 || (r >= 0x7f && r < 0xa0)) {
			return '?'
		}
		return r
	}, s)
}

// escapeC1 escapes the control characters that JSON allows unescaped but some
// terminals act on. In JSON they can occur only inside strings.
func escapeC1(s string) string {
	var out strings.Builder
	for _, r := range s {
		if r >= 0x7f && r < 0xa0 {
			_, _ = fmt.Fprintf(&out, `\u%04x`, r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// findTrace looks on disk first, which also finds sessions that have ended, and
// then asks the running agents, which may use other config directories.
func findTrace(id string) (string, error) {
	if id != "" {
		if !isPlainID(id) {
			return "", fmt.Errorf("not a session ID: %q", id)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path := traceOnDisk(id,
			envOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")),
			envOr("CODEX_HOME", filepath.Join(home, ".codex")))
		if path != "" {
			return path, nil
		}
	}
	sessions, warnings, err := collect(time.Now())
	if err != nil {
		return "", err
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "agls: warning:", w)
	}
	var cwd string
	if id == "" {
		if cwd, err = os.Getwd(); err != nil {
			return "", err
		}
	}
	return runningTrace(sessions, id, cwd)
}

// traceOnDisk returns the transcript of a session ID, or "" if neither agent
// has one. The ID must already be a plain name, as it becomes part of a glob.
func traceOnDisk(id, claudeRoot, codexRoot string) string {
	if m, _ := filepath.Glob(filepath.Join(claudeRoot, "projects", "*", id+".jsonl")); len(m) > 0 {
		return m[0]
	}
	// rollout-<time>-<id>.jsonl; comparing the whole tail rejects partial IDs.
	const prefix = len("rollout-2006-01-02T15-04-05-")
	m, _ := filepath.Glob(filepath.Join(codexRoot, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	for _, path := range m {
		if base := filepath.Base(path); len(base) > prefix && base[prefix:] == id+".jsonl" {
			return path
		}
	}
	return ""
}

// runningTrace picks the running session with the ID or, without one, the only
// session working in cwd.
func runningTrace(sessions []Session, id, cwd string) (string, error) {
	var found []Session
	for _, s := range sessions {
		if s.Transcript != "" && (id != "" && s.SessionID == id || id == "" && s.CWD == cwd) {
			found = append(found, s)
		}
	}
	switch {
	case len(found) == 0 && id != "":
		return "", fmt.Errorf("no trace file for session %s", id)
	case len(found) == 0:
		return "", errors.New("no agent with a trace file is running in this directory; pass a session ID (see `agls`)")
	case len(found) > 1 && id == "":
		lines := make([]string, len(found))
		for i, s := range found {
			lines[i] = fmt.Sprintf("  %s  %s", dash(s.SessionID), dash(s.AgentCLI))
		}
		return "", fmt.Errorf("several agents are running in this directory; pass a session ID:\n%s", strings.Join(lines, "\n"))
	}
	return found[0].Transcript, nil
}
