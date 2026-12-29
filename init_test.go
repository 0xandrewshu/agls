package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agls/internal/config"
)

func TestInit(t *testing.T) {
	for _, c := range []struct {
		name, answers string
		remote, ai    bool
	}{
		{"all yes", "YES\n y \n", true, true},
		{"all by Enter", "\n\n", false, false},
		{"only summaries", "n\ny\n", false, true},
		{"unclear answers are asked again", "maybe\ny\nwhat\nn\n", true, false},
		{"input ends", "y", true, false},
	} {
		dir := filepath.Join(t.TempDir(), "agls")
		var out, errs bytes.Buffer
		if err := createConfig(dir, strings.NewReader(c.answers), &out, &errs); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, err := config.LoadConfig(dir)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.Summary.EnableAI != c.ai || got.General.AlwaysAllHosts || len(got.Hosts) != 0 {
			t.Errorf("%s: config %+v", c.name, got)
		}
		if strings.Contains(out.String(), "give an AI agent") != c.remote {
			t.Errorf("%s: output:\n%s", c.name, &out)
		}
		data, err := os.ReadFile(filepath.Join(dir, "config.toml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, internal := range []string{"channel", "rc_repo", "dev_repo", "[update]", "copy it to", "reuse_connections"} {
			if strings.Contains(string(data), internal) {
				t.Errorf("%s: the config has %q", c.name, internal)
			}
		}
	}
}

func TestInitWithoutTerminal(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.json"), "{}")
	var out, errs bytes.Buffer
	if err := createConfig(dir, nil, &out, &errs); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "[y/N]") || !strings.Contains(errs.String(), "config.json") {
		t.Errorf("output:\n%s\nerrors:\n%s", &out, &errs)
	}
	if c, err := config.LoadConfig(dir); err != nil || c.Summary.EnableAI {
		t.Errorf("config %+v, %v", c, err)
	}
}

func TestInitKeepsConfig(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.toml")
	writeFile(t, file, "mine")
	var out bytes.Buffer
	err := createConfig(dir, strings.NewReader("y\ny\n"), &out, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "already exists") || out.Len() > 0 {
		t.Errorf("error %v, output %q", err, &out)
	}
	if data, _ := os.ReadFile(file); string(data) != "mine" {
		t.Errorf("the file is now %q", data)
	}
}
