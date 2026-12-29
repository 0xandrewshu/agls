// Package cli holds what the commands share: flags, jq filters, tables, progress and help strings.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func EnvOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// LocalName is what this machine is called in listings.
const LocalName = "local"

// FilterFlag defines --filter-jq and its shorthand.
func FilterFlag(flags *flag.FlagSet) *string {
	expr := flags.String("filter-jq", "", filterHelp)
	flags.StringVar(expr, "f", "", "short for --filter-jq")
	return expr
}

// BoolFlag defines a flag and its one-letter shorthand.
func BoolFlag(flags *flag.FlagSet, long, short, help string) *bool {
	value := flags.Bool(long, false, help)
	flags.BoolVar(value, short, false, "short for --"+long)
	return value
}

// Dash fills empty cells and strips control characters, so a hostile branch or
// directory name can't send escape sequences to the terminal.
func Dash(s string) string {
	if s == "" {
		return "-"
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return '?'
		}
		return r
	}, s)
}

func Uptime(secs int64) string {
	switch {
	case secs < 60:
		return strconv.FormatInt(secs, 10) + "s"
	case secs < 3600:
		return fmt.Sprintf("%dm", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%dh%02dm", secs/3600, secs%3600/60)
	}
	return fmt.Sprintf("%dd%02dh", secs/86400, secs%86400/3600)
}

func IsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func ReplaceControls(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (r < 0x20 || (r >= 0x7f && r < 0xa0)) {
			return '?'
		}
		return r
	}, s)
}

// EscapeC1 escapes the control characters that JSON allows unescaped but some
// terminals act on. In JSON they can occur only inside strings.
func EscapeC1(s string) string {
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

// ParseInterleaved parses flags that may come before or after other arguments,
// and returns the others.
func ParseInterleaved(flags *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

// ParseFlags parses flags for a command that takes nothing else.
func ParseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (to list other machines, use -a, or -H HOST for one)", flags.Arg(0))
	}
	return nil
}

// FlagGiven says whether any of the names was on the command line.
func FlagGiven(flags *flag.FlagSet, names ...string) bool {
	given := false
	flags.Visit(func(f *flag.Flag) { given = given || slices.Contains(names, f.Name) })
	return given
}

func LastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// CappedBuffer keeps at most max bytes, so a broken host can't exhaust memory.
type CappedBuffer struct {
	bytes.Buffer
	Max int
}

// CommandOutput runs a program and returns what it printed. Static scanners flag it, since the
// program's name is a variable. Every caller passes a fixed one (ps, lsof, git, herdr or rex), and
// no shell is involved. Keep it that way: never pass a name that comes from a file, another machine
// or the user.
func CommandOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: callers pass fixed program names, no shell
	cmd.Env = append(os.Environ(), "LC_NUMERIC=C")
	return cmd.Output()
}

func (b *CappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.Max {
		return 0, errors.New("reply too large")
	}
	return b.Buffer.Write(p)
}

const (
	MaxReply = 16 << 20
	// syntaxBreak goes where a command's syntax would pass 95 columns, the width
	// that all help is wrapped to.
	SyntaxBreak    = "\n        "
	FullHelp       = "add the PID, UPTIME, MEM and MODEL columns to the table"
	RawHelp        = "show full paths, and times and sizes as plain numbers"
	JsonHelp       = "print JSON instead of a table"
	NoMatch        = "No agents match the filter."
	commandTimeout = 5 * time.Second
)
