package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/itchyny/gojq"
)

const (
	formatFlags  = "-k,--jq-output-filter-key KEY[,ADDON...] | -o,--trace-output-jq EXPR"
	formatSyntax = "[" + formatFlags + "]"
	tracesSyntax = "agls trace [SESSION-ID|INDEX] [-a,--all-hosts | -H,--host HOST]" +
		syntaxBreak + "[-r,--raw | " + formatFlags + "]"

	// tracesFilter is what trace shows without any flags: the conversation, to read.
	tracesFilter = defaultBase + ",fmt_shell"
)

const tracesUsage = "Usage: " + tracesSyntax + `

Print a session's trace (transcript) as text, with colors: the user's prompts and the agent's
replies, as "-k ` + tracesFilter + `" does. Without an ID, print that of the agent running in
the current directory. -k and -o format it differently, and -r prints the file as it is.

If several agents are running there, it lists them instead. INDEX is an agent's "#" in that
list.

With "always_all_hosts = true" in the config file, -a is the default when there is a session ID
and no -H; -a=false looks only on this machine.

  -a, --all-hosts
      if the session isn't on this machine, look for it on the others; needs a session ID
  -H, --host
      the machine the session is on, as "agls sessions -a" names it; needs a session ID
  -r, --raw
      print the file exactly as it is, JSON lines, such as to save a copy
  -k, --jq-output-filter-key
      format the trace with a ready-made filter, then any addons, such as
      full_agents,last_10,fmt_shell; "agls jq" lists the keys. Default:
      ` + tracesFilter + `. Without a base filter, it uses full_agents: last_10
      means full_agents,last_10, which prints JSON lines; add fmt_shell for text
  -o, --trace-output-jq
      format the trace with your own jq expression. Its input is the list of all the file's
      JSON lines; strings it outputs are printed as text, other values as JSON`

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

// missingKey is the error for -k with nothing after it.
const missingKey = "flag needs an argument: -k KEY[,ADDON...]. Use `agls jq` to see valid keys"

// parseTraceFlags is parseInterleaved for flags with traceFormatFlags. It words
// the error for a -k without a key, both in what the flag package prints above
// the usage and in the error returned.
func parseTraceFlags(flags *flag.FlagSet, args []string, stderr io.Writer) ([]string, error) {
	var printed bytes.Buffer
	flags.SetOutput(&printed)
	rest, err := parseInterleaved(flags, args)
	flags.SetOutput(stderr)
	text := printed.String()
	// The flag package has no error type for this, only its text.
	if err != nil && (err.Error() == "flag needs an argument: -k" ||
		err.Error() == "flag needs an argument: -jq-output-filter-key") {
		text = strings.Replace(text, err.Error(), missingKey, 1)
		err = errors.New(missingKey)
	}
	_, _ = io.WriteString(stderr, text)
	return rest, err
}

// compile returns the expression the parsed flags ask for, or without any, the
// fallback chain of filter keys. A -k with no base filter is completed from
// defaults; see fillChain.
func (f traceFormat) compile(fallback, defaults string) (*gojq.Code, error) {
	// Checks for the flag, not its value, so `-k ""` is an unknown key rather than
	// no flag at all.
	keyGiven := flagGiven(f.flags, "k", "jq-output-filter-key")
	recipes := parseRecipes(traceRecipes)
	script, chain := *f.expr, fallback
	if keyGiven {
		if script != "" {
			return nil, errors.New("use --jq-output-filter-key or --trace-output-jq, not both")
		}
		chain = fillChain(recipes, *f.key, defaults)
	}
	if script == "" {
		var err error
		if script, err = chainScript(recipes, chain); err != nil {
			return nil, err
		}
	}
	return compileJQ(script)
}

// rawForOlderAgls guesses whether another machine's agls from before --raw is
// asking for a transcript. It expects the file as it is but doesn't say so: it
// runs exactly "traces ID" or "traces --all-hosts=false ID", over SSH without a
// terminal.
func rawForOlderAgls(flags *flag.FlagSet) bool {
	if flags.Name() != oldTracesName || os.Getenv("SSH_CONNECTION") == "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	return flags.NFlag() == 0 || flags.NFlag() == 1 && flags.Lookup("all-hosts").Value.String() == "false" && flagGiven(flags, "all-hosts")
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// oldTracesName is what `agls trace` was called. Other machines' agls still use
// it to ask for a transcript.
const oldTracesName = "agls traces"

// trace is `agls trace`.
func trace(args []string, stdout, stderr io.Writer) error {
	return printTrace("agls trace", args, stdout, stderr)
}

func oldTraces(args []string, stdout, stderr io.Writer) error {
	return printTrace(oldTracesName, args, stdout, stderr)
}

func printTrace(name string, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(flags.Output(), tracesUsage) }
	output := traceFormatFlags(flags)
	host := hostFlag(flags)
	allHosts := allHostsFlag(flags)
	raw := boolFlag(flags, "raw", "r", "print the file as it is")
	ids, err := parseTraceFlags(flags, args, stderr)
	if err != nil {
		return err
	}
	if len(ids) > 1 {
		return errors.New("trace takes at most one session ID or index")
	}
	if *raw && flagGiven(flags, "k", "jq-output-filter-key", "o", "trace-output-jq") {
		return errors.New("--raw prints the file as it is, so it can't go with -k or -o")
	}
	var id string
	if len(ids) == 1 {
		id = ids[0]
	}
	// An index counts agents in this directory, so as with no ID, it can't be
	// used with other machines. Nor does an older agls ask for one.
	index, isIndex := parseIndex(id)
	if isIndex {
		id = ""
	}
	if !*raw && id != "" && rawForOlderAgls(flags) && !isTerminal(stdout) {
		*raw = true
		_, _ = fmt.Fprintln(stderr, "agls: warning: printing the file as it is, as this looks like a request from an older agls; -k "+tracesFilter+" formats it")
	}
	var format *gojq.Code // nil prints the file as it is
	if !*raw {
		if format, err = output.compile(tracesFilter, defaultBase); err != nil {
			return err
		}
	}
	// The config must not break what can't be used with -a: no ID, or a named host.
	if id != "" && !flagGiven(flags, "host", "H") {
		applyAlwaysAllHosts(flags, allHosts, stderr)
	}
	if *allHosts {
		if *host != localName {
			return errBothHosts
		}
		if id == "" {
			return errors.New("--all-hosts needs a session ID (see `agls sessions -a`)")
		}
		if _, err := findTrace(id, 0); err != nil {
			if !isPlainID(id) {
				return err
			}
			if *host, err = findHost(id, newSSHRunner(context.Background(), defaultTimeout), stderr); err != nil {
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
	if isIndex && index == 0 {
		return errors.New("the index starts at 1")
	}
	path, err := findTrace(id, index)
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
// on. An expression can still use harmlessCodes, as fmt_shell does.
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
// then asks the running agents, which may use other config directories. See
// runningTrace for index.
func findTrace(id string, index int) (string, error) {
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
	return runningTrace(sessions, id, index, cwd)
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

// parseIndex reads an index into the agents of a directory. Session IDs aren't
// plain numbers.
func parseIndex(arg string) (index int, ok bool) {
	n, err := strconv.ParseUint(arg, 10, 31)
	return int(n), err == nil
}

// runningTrace picks the running session with the ID. Without one, it picks from
// the sessions working in cwd: the one at the index, which starts at 1, or if
// that's 0, the only one.
func runningTrace(sessions []Session, id string, index int, cwd string) (string, error) {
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
	case id == "" && (index > len(found) || index == 0 && len(found) > 1):
		sortAgents(found)
		var table strings.Builder
		tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
		// Writing to a strings.Builder can't fail.
		_, _ = fmt.Fprintln(tw, "  #\tSESSION ID\tAGENT")
		for i, s := range found {
			_, _ = fmt.Fprintf(tw, "  %d\t%s\t%s\n", i+1, dash(s.SessionID), dash(s.AgentCLI))
		}
		_ = tw.Flush()
		problem := "several agents are running in this directory; pass a session ID or index (#)"
		if index > 0 {
			problem = fmt.Sprintf("no agent %d in this directory; pass a session ID or index (#)", index)
		}
		return "", fmt.Errorf("%s:\n%s", problem, strings.TrimSuffix(table.String(), "\n"))
	}
	if index > 0 {
		sortAgents(found)
		return found[index-1].Transcript, nil
	}
	return found[0].Transcript, nil
}
