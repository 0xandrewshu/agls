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

func TestConfigCreatesFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agls")
	if err := setConfig(dir, "enable_ai", "maybe", io.Discard, io.Discard); err == nil {
		t.Error("a bad value was accepted")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("a bad value created the folder")
	}
	var out bytes.Buffer
	if err := setConfig(dir, "enable_ai", "true", &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Created", "Set enable_ai = true", "to Anthropic"} {
		if !strings.Contains(out.String(), text) {
			t.Errorf("output lacks %q:\n%s", text, &out)
		}
	}
	if err := setConfig(dir, "default_command", "tui", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if c, err := config.LoadConfig(dir); err != nil || !c.Summary.EnableAI || c.General.DefaultCommand != "tui" {
		t.Errorf("config %+v, %v", c, err)
	}
}

func TestConfigKeepsLinkAndMode(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "dotfiles", "agls.toml"), filepath.Join(dir, "config.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := setConfig(dir, "rex", "false", io.Discard, io.Discard); err == nil {
		t.Error("a broken link was replaced")
	}
	writeFile(t, target, "# mine\n")
	if err := os.Chmod(target, 0o640); err != nil { //nolint:gosec // G302: to see that it's kept
		t.Fatal(err)
	}
	if err := setConfig(dir, "rex", "false", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("the link is now %q, %v", got, err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "# mine\n\n[discovery]\nrex = false\n" {
		t.Errorf("file %q, %v", data, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
}
