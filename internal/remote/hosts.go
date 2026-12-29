package remote

import (
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"strings"

	"agls/internal/config"

	"agls/internal/cli"
)

// Target is one machine to ask, and how SSH reaches it.
type Target struct {
	Name   string
	Source string
	Dest   string
	Opts   []string // extra ssh options
}

// SafeDest rejects destinations ssh could read as an option or split apart.
func SafeDest(dest string) bool {
	return dest != "" && !strings.HasPrefix(dest, "-") && !strings.ContainsAny(dest, " \t\r\n,")
}

func parseHerdr(data []byte) ([]Target, error) {
	var machines []struct {
		Label   string `json:"label"`
		Target  string `json:"target"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(data, &machines); err != nil {
		return nil, err
	}
	var targets []Target
	for _, m := range machines {
		if m.Enabled {
			targets = append(targets, Target{Name: m.Label, Source: "herdr", Dest: m.Target})
		}
	}
	return targets, nil
}

// parseRex reads `rex hosts --json`. Only ssh:// endpoints give shell access;
// other hosts are returned as skipped.
func parseRex(data []byte) (targets []Target, skipped []string, err error) {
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
		targets = append(targets, Target{Name: h.Label, Source: "rex", Dest: endpoints[i]})
	}
	return targets, skipped, nil
}

// dedupe keeps the first target for each name and each destination, so a
// machine known to several tools is asked once.
func dedupe(targets []Target) []Target {
	seen := map[string]bool{}
	var out []Target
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
func discover(c config.Config) ([]Target, []HostStatus, []string) {
	var targets []Target
	var failed []HostStatus
	var warnings []string

	// The user's own entries come first, so they win over other sources.
	for _, h := range c.Hosts {
		dest := h.SSH
		if dest == "" {
			dest = h.Name
		}
		targets = append(targets, Target{Name: h.Name, Source: "config", Dest: dest})
	}
	if config.Enabled(c.Discovery.Herdr) {
		if data, ok, err := toolOutput("herdr", "machine", "list", "--json"); ok {
			found, perr := parseHerdr(data)
			if err := errors.Join(err, perr); err != nil {
				failed = append(failed, HostStatus{Name: "herdr", Source: "herdr", Error: "listing machines: " + err.Error()})
			}
			targets = append(targets, found...)
		}
	}
	if config.Enabled(c.Discovery.Rex) {
		if data, ok, err := toolOutput("rex", "hosts", "--json"); ok {
			found, skipped, perr := parseRex(data)
			if err := errors.Join(err, perr); err != nil {
				failed = append(failed, HostStatus{Name: "rex", Source: "rex", Error: "listing hosts: " + err.Error()})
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
	out, err = cli.CommandOutput(name, args...)
	return out, true, err
}
