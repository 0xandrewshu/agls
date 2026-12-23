package main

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

// filter picks sessions with a jq expression; nil keeps them all.
type filter struct{ code *gojq.Code }

// newFilter compiles the expression, so a typo fails before any machine is asked.
func newFilter(expr string) (*filter, error) {
	if expr == "" {
		return nil, nil
	}
	code, err := compileJQ(expr)
	if err != nil {
		return nil, err
	}
	return &filter{code}, nil
}

func compileJQ(expr string) (*gojq.Code, error) {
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

// applyFilter keeps the items for which the expression, run on the item's JSON,
// yields anything but false or null. So both `.status == "busy"` and
// `select(.status == "busy")` work. Items are never rewritten.
func applyFilter[T any](f *filter, items []T) ([]T, error) {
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

func currentFlag(flags *flag.FlagSet) *bool {
	return boolFlag(flags, "current", "c", "keep only those in the current directory")
}

// currentDirs returns the current directory, both as the shell names it and
// with symlinks resolved, which is how agents mostly record theirs.
func currentDirs() ([]string, error) {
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

// inDirs keeps the items whose working directory is one of dirs, not below it.
func inDirs[T any](dirs []string, items []T, cwd func(T) string) []T {
	kept := []T{}
	for _, item := range items {
		if slices.Contains(dirs, cwd(item)) {
			kept = append(kept, item)
		}
	}
	return kept
}

func (f *filter) matches(item any) (bool, error) {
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
