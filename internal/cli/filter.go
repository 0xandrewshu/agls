package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/itchyny/gojq"
)

const filterHelp = "keep only the agents for which this jq expression is true"

// Filter picks sessions with a jq expression; nil keeps them all.
type Filter struct{ code *gojq.Code }

// NewFilter compiles the expression, so a typo fails before any machine is asked.
func NewFilter(expr string) (*Filter, error) {
	if expr == "" {
		return nil, nil
	}
	code, err := CompileJQ(expr)
	if err != nil {
		return nil, err
	}
	return &Filter{code}, nil
}

func CompileJQ(expr string) (*gojq.Code, error) {
	query, err := gojq.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("bad jq expression: %w", err)
	}
	code, err := gojq.Compile(query)
	if err != nil {
		return nil, fmt.Errorf("bad jq expression: %w", err)
	}
	return code, nil
}

// ApplyFilter keeps the items for which the expression, run on the item's JSON,
// yields anything but false or null. So both `.status == "busy"` and
// `select(.status == "busy")` work. Items are never rewritten.
func ApplyFilter[T any](f *Filter, items []T) ([]T, error) {
	if f == nil {
		return items, nil
	}
	kept := []T{}
	for _, item := range items {
		ok, err := f.matches(item)
		if err != nil {
			return nil, fmt.Errorf("jq filter: %w", err)
		}
		if ok {
			kept = append(kept, item)
		}
	}
	return kept, nil
}

func CurrentFlag(flags *flag.FlagSet) *bool {
	return BoolFlag(flags, "current", "c", "keep only those in the current directory")
}

// CurrentDirs returns the current directory, both as the shell names it and
// with symlinks resolved, which is how agents mostly record theirs.
func CurrentDirs() ([]string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("--current: %w", err)
	}
	dirs := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		dirs = append(dirs, real)
	}
	return dirs, nil
}

// InDirs keeps the items whose working directory is one of dirs, not below it.
func InDirs[T any](dirs []string, items []T, cwd func(T) string) []T {
	kept := []T{}
	for _, item := range items {
		if slices.Contains(dirs, cwd(item)) {
			kept = append(kept, item)
		}
	}
	return kept
}

func (f *Filter) matches(item any) (bool, error) {
	data, err := json.Marshal(item)
	if err != nil {
		return false, err
	}
	var input map[string]any
	if err := json.Unmarshal(data, &input); err != nil {
		return false, err
	}
	results := f.code.Run(input)
	for {
		v, more := results.Next()
		if !more {
			return false, nil
		}
		if err, failed := v.(error); failed {
			return false, err
		}
		if v != nil && v != false {
			return true, nil
		}
	}
}
