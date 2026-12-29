package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agls/internal/config"
)

// default_command is only for running agls without arguments.
func TestChooseCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, c := range []struct {
		config  string
		args    []string
		name    string
		rest    []string
		warning string
	}{
		{"", nil, "", nil, ""},
		{`general.default_command = "tui"`, nil, "tui", nil, ""},
		{`general.default_command = "tui"`, []string{"agents", "-a"}, "agents", []string{"-a"}, ""},
		{`general.default_command = "tui"`, []string{"-h"}, "-h", nil, ""},
		{`general.default_command = "update"`, nil, "", nil, "default_command must be one of agents"},
	} {
		writeFile(t, filepath.Join(dir, "agls", "config.toml"), c.config)
		var errs bytes.Buffer
		name, rest := chooseCommand(c.args, &errs)
		if name != c.name || !slices.Equal(rest, c.rest) {
			t.Errorf("%q, %q: got %q %q", c.config, c.args, name, rest)
		}
		if !strings.Contains(errs.String(), c.warning) || (c.warning == "") != (errs.Len() == 0) {
			t.Errorf("%q: warnings %q", c.config, &errs)
		}
	}
}

func TestDefaultCommandsExist(t *testing.T) {
	for _, name := range config.DefaultCommands {
		if commands[name] == nil {
			t.Errorf("no command %q", name)
		}
	}
}
