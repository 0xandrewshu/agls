package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// config is ~/.config/agls/config.json: which other machines `agls agents` asks.
type config struct {
	Herdr *bool         `json:"herdr"` // saved Herdr machines; default true
	Rex   *bool         `json:"rex"`   // Rex hosts with an ssh:// endpoint; default true
	Hosts []hostEntry   `json:"hosts"`
	Incus []incusSource `json:"incus"`
}

type hostEntry struct {
	Name string `json:"name"`
	SSH  string `json:"ssh"` // destination; default: Name
}

// incusSource lists the running VMs of an Incus host and reaches them through it.
type incusSource struct {
	Host         string   `json:"host"`          // SSH destination of the Incus host
	User         string   `json:"user"`          // account in the VMs that runs the agents
	Match        []string `json:"match"`         // name globs; default: every VM
	IdentityFile string   `json:"identity_file"` // key for the VMs, if SSH needs telling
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

// loadConfig returns the defaults if there is no file. Unknown keys are errors,
// so a typo can't silently drop machines.
func loadConfig(file string) (config, error) {
	var c config
	data, err := os.ReadFile(file) //nolint:gosec // G304: the user's own config file
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("%s: %w", file, err)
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

var (
	vmName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	// Interfaces whose addresses don't reach the VM from its Incus host.
	skipInterface = regexp.MustCompile(`^(lo$|tailscale|docker|br-|veth)`)
)

// parseIncus reads `incus list --format json` and returns the running VMs that
// match, each reached by jumping through the Incus host.
func parseIncus(data []byte, src incusSource, knownHosts string) ([]target, []string, error) {
	var instances []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		State  struct {
			Network map[string]struct {
				Addresses []struct {
					Family  string `json:"family"`
					Scope   string `json:"scope"`
					Address string `json:"address"`
				} `json:"addresses"`
			} `json:"network"`
		} `json:"state"`
	}
	if err := json.Unmarshal(data, &instances); err != nil {
		return nil, nil, err
	}
	var targets []target
	var warnings []string
	for _, in := range instances {
		matches := len(src.Match) == 0 || slices.ContainsFunc(src.Match, func(glob string) bool {
			ok, _ := path.Match(glob, in.Name)
			return ok
		})
		if !matches || in.Status != "Running" || !vmName.MatchString(in.Name) {
			continue
		}
		var interfaces []string
		for name := range in.State.Network {
			if !skipInterface.MatchString(name) {
				interfaces = append(interfaces, name)
			}
		}
		slices.Sort(interfaces)
		address := ""
		for _, name := range interfaces {
			for _, a := range in.State.Network[name].Addresses {
				if address == "" && a.Family == "inet" && a.Scope == "global" && safeDest(a.Address) {
					address = a.Address
				}
			}
		}
		if address == "" {
			warnings = append(warnings, in.Name+" is running but has no IPv4 address")
			continue
		}
		// VMs are rebuilt often and reuse addresses, so their host keys are
		// filed by name in agls's own file and accepted on first sight.
		opts := []string{
			"-o", "ProxyJump=" + src.Host,
			"-o", "HostKeyAlias=" + in.Name,
			"-o", `UserKnownHostsFile="` + knownHosts + `"`, // quoted: may hold spaces
			"-o", "StrictHostKeyChecking=accept-new",
		}
		if src.User != "" {
			opts = append(opts, "-o", "User="+src.User)
		}
		if src.IdentityFile != "" {
			opts = append(opts, "-i", src.IdentityFile)
		}
		targets = append(targets, target{Name: in.Name, Source: "incus", Dest: address, Opts: opts})
	}
	return targets, warnings, nil
}

// dedupe keeps the first target for each name and each destination, so a
// machine known to several tools is asked once.
func dedupe(targets []target) []target {
	seen := map[string]bool{}
	var out []target
	for _, t := range targets {
		name := "name:" + t.Name
		dest := "dest:" + t.Dest + " " + strings.Join(t.Opts, " ")
		if !seen[name] && !seen[dest] {
			out = append(out, t)
		}
		seen[name], seen[dest] = true, true
	}
	return out
}

// discover gathers targets from the config and the tools it enables. A source
// that fails is reported and the rest still run.
func discover(c config, dir string, ssh sshRunner) ([]target, []hostStatus, []string) {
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
	if enabled(c.Herdr) {
		if data, ok, err := toolOutput("herdr", "machine", "list", "--json"); ok {
			found, perr := parseHerdr(data)
			if err := errors.Join(err, perr); err != nil {
				failed = append(failed, hostStatus{Name: "herdr", Source: "herdr", Error: "listing machines: " + err.Error()})
			}
			targets = append(targets, found...)
		}
	}
	if enabled(c.Rex) {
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
	for _, src := range c.Incus {
		status := hostStatus{Name: src.Host, Source: "incus"}
		if !safeDest(src.Host) {
			status.Error = "bad Incus host name"
			failed = append(failed, status)
			continue
		}
		data, err := ssh(target{Dest: src.Host}, "incus list --format json")
		var found []target
		var notes []string
		if err == nil {
			found, notes, err = parseIncus(data, src, filepath.Join(dir, "known_hosts"))
		}
		if err != nil {
			// Not "no VMs": say that they couldn't be listed.
			status.Error = "listing VMs: " + err.Error()
			failed = append(failed, status)
		}
		targets = append(targets, found...)
		warnings = append(warnings, notes...)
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
