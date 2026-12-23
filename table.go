package main

import (
	"cmp"
	"os"
	"path"
	"strings"
)

// compareMachines puts this machine first and the others in alphabetical order.
func compareMachines(a, b string) int {
	return cmp.Or(
		cmp.Compare(boolRank(a != localName), boolRank(b != localName)),
		cmp.Compare(strings.ToLower(a), strings.ToLower(b)),
		cmp.Compare(a, b),
	)
}

// compareKnown sorts paths or session IDs, with unknown ones last.
func compareKnown(a, b string) int {
	return cmp.Or(cmp.Compare(boolRank(a == ""), boolRank(b == "")), cmp.Compare(a, b))
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// userHome is this user's home folder, or "" if it isn't known.
func userHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// shortPath shortens a home folder at the start of a path, for tables: "~" for
// home, and for a folder of the same user name on another machine; "~name" for
// another user's. Another machine doesn't say where its home folders are, so
// those are recognized by the usual places.
func shortPath(p, home string) string {
	home = path.Clean(home) // "." if it isn't known
	if path.IsAbs(home) && home != "/" {
		if rest, ok := strings.CutPrefix(p, home); ok && (rest == "" || rest[0] == '/') {
			return "~" + rest
		}
	}
	if rest, ok := strings.CutPrefix(p, "/root"); ok && (rest == "" || rest[0] == '/') {
		return "~root" + rest
	}
	for _, parent := range []string{"/home/", "/Users/"} {
		rest, ok := strings.CutPrefix(p, parent)
		if !ok {
			continue
		}
		user, _, _ := strings.Cut(rest, "/")
		switch user {
		case "", "Shared": // /Users/Shared is a common folder on macOS
			return p
		case path.Base(home):
			return "~" + rest[len(user):]
		}
		return "~" + rest
	}
	return p
}

// pathEnds is how much of each end of a long path a table shows.
const pathEnds = 16

// tablePath is a path as tables show it: with home folders shortened, and each
// folder above the last cut to its first letter, as the fish shell's prompt does.
// The middle is left out if it's still long.
func tablePath(p, home string) string {
	parts := strings.Split(shortPath(p, home), "/")
	for i, part := range parts[:len(parts)-1] {
		if i == 0 { // "~", "~name" or, before the first slash, nothing
			continue
		}
		letters := 1
		if strings.HasPrefix(part, ".") {
			letters = 2 // a hidden folder's dot says little
		}
		if name := []rune(part); len(name) > letters {
			parts[i] = string(name[:letters])
		}
	}
	const gap = "..."
	short := []rune(strings.Join(parts, "/"))
	if len(short) <= 2*pathEnds+len(gap) {
		return string(short)
	}
	return string(short[:pathEnds]) + gap + string(short[len(short)-pathEnds:])
}
