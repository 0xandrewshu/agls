package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// config is ~/.config/agls/config.toml: which other machines `agls agents` asks, which builds
// `agls update` installs, and whether `agls summary` may use a model.
type config struct {
	// AlwaysAllHosts is as if --all-hosts were given to each command that has it; default false.
	AlwaysAllHosts bool `toml:"always_all_hosts"`
	// SummaryShortURL is as if --short-urls were given to summary; default false.
	SummaryShortURL bool `toml:"summary_short_url"`

	Hosts     []hostEntry   `toml:"hosts"`
	Discovery discovery     `toml:"discovery"`
	Update    updateConfig  `toml:"update"`
	Summary   summaryConfig `toml:"summary"`

	// removed names settings in the file that agls no longer has. An error would
	// drop the file's machines over a setting that only made things faster.
	removed []string
}

// discovery is where to look for machines that aren't listed under hosts.
type discovery struct {
	Herdr *bool `toml:"herdr"` // saved Herdr machines; default true
	Rex   *bool `toml:"rex"`   // Rex hosts with an ssh:// endpoint; default true
}

type hostEntry struct {
	Name string `toml:"name"`
	SSH  string `toml:"ssh"` // destination; default: Name
}

// target is one machine to ask, and how SSH reaches it.
type target struct {
	Name   string
	Source string
	Dest   string
	Opts   []string // extra ssh options
}

func configDir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "agls"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "agls"), nil
}

// loadConfig reads config.toml in dir, and returns the defaults if there is
// none. Unknown keys are errors, so a typo can't silently drop machines, and so
// is having only the config.json that releases up to v0.9.0 read.
func loadConfig(dir string) (config, error) {
	var c config
	file := filepath.Join(dir, "config.toml")
	meta, err := toml.DecodeFile(file, &c)
	if errors.Is(err, fs.ErrNotExist) {
		old := filepath.Join(dir, "config.json")
		if _, err := os.Stat(old); err == nil {
			return config{}, fmt.Errorf("%s is no longer read; move its settings to config.toml, with herdr and rex under [discovery]", old)
		}
		return c, c.Update.check()
	}
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", file, err)
	}
	for _, key := range meta.Undecoded() {
		name := key.String()
		switch strings.ToLower(name) { // the decoder ignores case too
		case "network": // held only the next two
		case "network.reuse_connections", "network.reuse_connections_duration_seconds":
			c.removed = append(c.removed, name)
		default:
			return config{}, fmt.Errorf("%s: unknown setting %q", file, name)
		}
	}
	if err := c.Update.check(); err != nil {
		return config{}, fmt.Errorf("%s: %w", file, err)
	}
	return c, nil
}

func enabled(setting *bool) bool { return setting == nil || *setting }

// safeDest rejects destinations ssh could read as an option or split apart.
func safeDest(dest string) bool {
	return dest != "" && !strings.HasPrefix(dest, "-") && !strings.ContainsAny(dest, " \t\r\n,")
}

func parseHerdr(data []byte) ([]target, error) {
	var machines []struct {
		Label   string `json:"label"`
		Target  string `json:"target"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(data, &machines); err != nil {
		return nil, err
	}
	var targets []target
	for _, m := range machines {
		if m.Enabled {
			targets = append(targets, target{Name: m.Label, Source: "herdr", Dest: m.Target})
		}
	}
	return targets, nil
}

// parseRex reads `rex hosts --json`. Only ssh:// endpoints give shell access;
// other hosts are returned as skipped.
func parseRex(data []byte) (targets []target, skipped []string, err error) {
	var list struct {
		Hosts []struct {
			Label     string   `json:"label"`
			Endpoint  string   `json:"endpoint"`
			Endpoints []string `json:"endpoints"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, nil, err
	}
	for _, h := range list.Hosts {
		endpoints := append(h.Endpoints, h.Endpoint)
		i := slices.IndexFunc(endpoints, func(e string) bool { return strings.HasPrefix(e, "ssh://") })
		if i < 0 {
			skipped = append(skipped, h.Label)
			continue
		}
		targets = append(targets, target{Name: h.Label, Source: "rex", Dest: endpoints[i]})
	}
	return targets, skipped, nil
}

// dedupe keeps the first target for each name and each destination, so a
// machine known to several tools is asked once.
func dedupe(targets []target) []target {
	seen := map[string]bool{}
	var out []target
	for _, t := range targets {
		name := "name:" + t.Name
		dest := "dest:" + t.Dest
		if !seen[name] && !seen[dest] {
			out = append(out, t)
		}
		seen[name], seen[dest] = true, true
	}
	return out
}

// discover gathers targets from the config and the tools it enables. A source
// that fails is reported and the rest still run.
func discover(c config) ([]target, []hostStatus, []string) {
	var targets []target
	var failed []hostStatus
	var warnings []string

	// The user's own entries come first, so they win over other sources.
	for _, h := range c.Hosts {
		dest := h.SSH
		if dest == "" {
			dest = h.Name
		}
		targets = append(targets, target{Name: h.Name, Source: "config", Dest: dest})
	}
	if enabled(c.Discovery.Herdr) {
		if data, ok, err := toolOutput("herdr", "machine", "list", "--json"); ok {
			found, perr := parseHerdr(data)
			if err := errors.Join(err, perr); err != nil {
				failed = append(failed, hostStatus{Name: "herdr", Source: "herdr", Error: "listing machines: " + err.Error()})
			}
			targets = append(targets, found...)
		}
	}
	if enabled(c.Discovery.Rex) {
		if data, ok, err := toolOutput("rex", "hosts", "--json"); ok {
			found, skipped, perr := parseRex(data)
			if err := errors.Join(err, perr); err != nil {
				failed = append(failed, hostStatus{Name: "rex", Source: "rex", Error: "listing hosts: " + err.Error()})
			}
			targets = append(targets, found...)
			for _, name := range skipped {
				warnings = append(warnings, "Rex host "+name+" has no ssh:// endpoint; add it under \"hosts\" to include it")
			}
		}
	}
	return dedupe(targets), failed, warnings
}

// toolOutput runs an optional tool; ok is false if it isn't installed.
func toolOutput(name string, args ...string) (out []byte, ok bool, err error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, false, nil //nolint:nilerr // a tool that isn't installed has no machines
	}
	out, err = commandOutput(name, args...)
	return out, true, err
}
