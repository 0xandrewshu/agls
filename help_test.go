package main

import (
	"reflect"
	"strings"
	"testing"

	"agls/internal/tui"

	"agls/internal/summary"

	"agls/internal/trace"

	"agls/internal/remote"

	"agls/internal/update"

	"agls/internal/agent"
)

// -f takes field names, so help has to list every one.
func TestHelpListsEveryField(t *testing.T) {
	_, list, _ := strings.Cut(helpText, "Fields: ")
	list, _, _ = strings.Cut(list, ".\n")
	listed := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		listed[strings.TrimSpace(name)] = true
	}
	fields := reflect.TypeOf(agent.Session{})
	for i := range fields.NumField() {
		name, _, _ := strings.Cut(fields.Field(i).Tag.Get("json"), ",")
		if !listed[name] {
			t.Errorf("help doesn't list the field %q", name)
		}
	}
}

// Help is wrapped by hand, so that the terminal doesn't break lines anywhere.
func TestHelpFitsWidth(t *testing.T) {
	const width = 95
	for name, text := range map[string]string{
		"help": helpText, "usage": usage, "agents": remote.AgentsHelp, "sessions": trace.SessionsHelp, "trace": trace.TracesUsage,
		"live": trace.LiveHelp, "summary": summary.Help, "tui": tui.Help, "jq": trace.RecipesHelp, "init": initHelp, "doctor": doctorHelp, "config": configHelp, "config file": initIntro, "version": update.VersionHelp, "update": update.UpdateHelp,
	} {
		for _, line := range strings.Split(text, "\n") {
			if n := len([]rune(line)); n > width {
				t.Errorf("%s: %d columns, over %d: %s", name, n, width, line)
			}
		}
	}
}

// Released versions look for these in the help of other machines' agls.
func TestUsageHasWhatOlderAglsLookFor(t *testing.T) {
	for _, text := range []string{"--all-hosts", "--current", "agls sessions ", "agls traces "} {
		if !strings.Contains(usage, text) {
			t.Errorf("usage lacks %q", text)
		}
	}
}
