package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctor(t *testing.T) {
	for _, c := range []struct {
		name, config string
		fails        bool
		want         []string // in this order
	}{
		{"fine", "[general]\nalways_all_hosts = true\n[[hosts]]\nname = \"box\"", false, []string{"no problems found"}},
		{"every error is listed", "always_all_hosts = true\n[general]\ndefault_command = \"update\"\nenable_ai = true\n[future]\nx = 1\n[update]\nchannel = \"nope\"", true, []string{
			`error: setting "always_all_hosts" belongs under [general]`, `error: setting "general.enable_ai" belongs under [summary]`,
			`error: unknown setting "future"`, "error: [update] channel", "error: [general] default_command",
		}},
		{"broken", "x = ", true, []string{"error: toml: line 1"}},
		{"extra", "[network]\nreuse_connections = true\n[[hosts]]\nname = \"a\"\n[[hosts]]\nname = \"a\"\nssh = \"b\"\n[[hosts]]\nname = \"c\"\nssh = \"b\"\n[[hosts]]\nssh = \"d\"\n[[hosts]]\nname = \"-e\"", false, []string{
			"warning: network.reuse_connections no longer", `"a" is listed more than once`, `"c" has the same SSH destination`, "number 4 has no name", `"-e" can't be asked`,
		}},
		{"an empty section that is gone", "[network]", false, []string{"warning: [network] no longer"}},
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "config.toml"), c.config)
		var out bytes.Buffer
		if err := checkConfig(dir, &out); (err != nil) != c.fails {
			t.Errorf("%s: error %v", c.name, err)
		}
		if n := strings.Count(out.String(), "\n"); len(c.want) > 1 && n != len(c.want)+1 {
			t.Errorf("%s: %d lines, want %d:\n%s", c.name, n, len(c.want)+1, &out)
		}
		rest := out.String()
		for _, text := range c.want {
			_, after, found := strings.Cut(rest, text)
			if !found {
				t.Errorf("%s: lacks %q, or it is out of order:\n%s", c.name, text, &out)
				break
			}
			rest = after
		}
	}
}

func TestDoctorFiles(t *testing.T) {
	dir := t.TempDir()
	check := func(fails bool, want string) {
		t.Helper()
		var out bytes.Buffer
		if err := checkConfig(dir, &out); (err != nil) != fails || !strings.Contains(out.String(), want) {
			t.Errorf("error %v, want %q in:\n%s", err, want, &out)
		}
	}
	check(false, "uses the defaults")
	writeFile(t, filepath.Join(dir, "config.json"), "{}")
	check(true, "error: there is only a config.json")
	writeFile(t, filepath.Join(dir, "config.toml"), "")
	check(false, "warning: the config.json beside it")
}
