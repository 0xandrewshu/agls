// Package config reads config.toml.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is ~/.config/agls/config.toml: which other machines `agls agents` asks, which builds
// `agls update` installs, and whether `agls summary` may use a model.
type Config struct {
	General   generalConfig `toml:"general"`
	Hosts     []hostEntry   `toml:"hosts"`
	Discovery discovery     `toml:"discovery"`
	Update    UpdateConfig  `toml:"update"`
	Summary   summaryConfig `toml:"summary"`

	// removed names settings in the file that agls no longer has. An error would
	// drop the file's machines over a setting that only made things faster.
	Removed []string `toml:"-"`
}

// generalConfig is [general] in the config file.
type generalConfig struct {
	// AlwaysAllHosts is as if --all-hosts were given to each command that has it; default false.
	AlwaysAllHosts bool `toml:"always_all_hosts"`
	// SummaryShortURL is as if --short-urls were given to summary; default false.
	SummaryShortURL bool `toml:"summary_short_url"`
	// DefaultCommand is what `agls` runs without arguments, one of DefaultCommands. Empty, the
	// default, prints the usage.
	DefaultCommand string `toml:"default_command"`
}

// DefaultCommands are the values of default_command: the commands that show agents or sessions.
var DefaultCommands = []string{"agents", "sessions", "trace", "live", "summary", "tui"}

// discovery is where to look for machines that aren't listed under hosts.
type discovery struct {
	Herdr *bool `toml:"herdr"` // saved Herdr machines; default true
	Rex   *bool `toml:"rex"`   // Rex hosts with an ssh:// endpoint; default true
}

type hostEntry struct {
	Name string `toml:"name"`
	SSH  string `toml:"ssh"` // destination; default: Name
}

func ConfigDir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "agls"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "agls"), nil
}

// Problem is something wrong with the config file.
type Problem struct {
	Text string
	// Fatal is whether agls ignores the whole file over it. Otherwise it's something to clean up.
	Fatal bool
}

// sections are where each setting outside [[hosts]] belongs, to say so of a misplaced one.
var sections = map[string]string{
	"always_all_hosts": "general", "summary_short_url": "general", "default_command": "general",
	"herdr": "discovery", "rex": "discovery",
	"enable_ai": "summary",
	"channel":   "update", "rc_repo": "update", "dev_repo": "update",
}

// LoadConfig reads config.toml in dir, and returns the defaults if there is
// none. Unknown keys are errors, so a typo can't silently drop machines, and so
// is having only the config.json that releases up to v0.9.0 read.
func LoadConfig(dir string) (Config, error) {
	c, problems := Check(dir)
	for _, p := range problems {
		if p.Fatal {
			return Config{}, fmt.Errorf("%s: %s (\"agls doctor\" checks the file)", filepath.Join(dir, "config.toml"), p.Text)
		}
	}
	return c, nil
}

// Check reads config.toml in dir as LoadConfig does, and returns everything wrong
// with it, in the file's order where there is one. The config is only to be used if nothing is fatal.
func Check(dir string) (Config, []Problem) {
	_, oldErr := os.Stat(filepath.Join(dir, "config.json"))
	data, err := os.ReadFile(filepath.Join(dir, "config.toml")) //nolint:gosec // G304: agls's own config file
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return Config{}, []Problem{{err.Error(), true}}
	}
	c, problems := parse(string(data))
	switch {
	case missing && oldErr == nil:
		problems = slices.Insert(problems, 0, Problem{"there is only a config.json, which is no longer read; move its settings to config.toml, with herdr and rex under [discovery]", true})
	case oldErr == nil:
		problems = slices.Insert(problems, 0, Problem{"the config.json beside it is no longer read; delete it", false})
	}
	return c, problems
}

// parse reads the text of a config.toml, and returns everything wrong with it.
func parse(text string) (Config, []Problem) {
	var c Config
	var problems []Problem
	add := func(fatal bool, format string, args ...any) {
		problems = append(problems, Problem{fmt.Sprintf(format, args...), fatal})
	}
	meta, err := toml.Decode(text, &c)
	if err != nil { // the decoder stops at the first
		add(true, "%v", err)
		return c, problems
	}

	network := false
	var reported []string
	for _, key := range meta.Undecoded() {
		name := key.String()
		// A section that is reported covers what is in it.
		if slices.ContainsFunc(reported, func(r string) bool { return name == r || strings.HasPrefix(name, r+".") }) {
			continue
		}
		switch strings.ToLower(name) { // the decoder ignores case too
		case "network": // held only the next two
			network = true
			continue
		case "network.reuse_connections", "network.reuse_connections_duration_seconds":
			c.Removed = append(c.Removed, name)
			add(false, "%s no longer does anything; remove it", name)
			continue
		}
		reported = append(reported, name)
		if section, ok := sections[strings.ToLower(key[len(key)-1])]; ok {
			add(true, "setting %q belongs under [%s]", name, section)
		} else {
			add(true, "unknown setting %q", name)
		}
	}
	if network && len(c.Removed) == 0 {
		add(false, "[network] no longer does anything; remove it")
	}
	if err := c.Update.Check(); err != nil {
		add(true, "%v", err)
	}
	if name := c.General.DefaultCommand; name != "" && !slices.Contains(DefaultCommands, name) {
		add(true, "[general] default_command must be one of %s, not %q", strings.Join(DefaultCommands, ", "), name)
	}
	return c, problems
}

func Enabled(setting *bool) bool { return setting == nil || *setting }

// UpdateConfig is [update] in config.toml: which builds `agls update` installs, and from where.
type UpdateConfig struct {
	// Channel is "release" (the default), "rc" or "dev".
	Channel string `toml:"channel"`
	// RCRepo and DevRepo are the GitHub repos, as owner/name, that the rc and dev channels' builds
	// come from, such as a private one. Empty for agls's own.
	RCRepo  string `toml:"rc_repo"`
	DevRepo string `toml:"dev_repo"`
}

// summaryConfig is [summary] in the config file.
type summaryConfig struct {
	// EnableAI lets `agls summary` send conversations to a model; default false.
	EnableAI bool `toml:"enable_ai"`
}

// githubRepo is a GitHub repo as owner/name, with the characters GitHub allows in each.
var githubRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

func validRepo(r string) bool {
	return githubRepo.MatchString(r) && !strings.HasSuffix(r, "/.") && !strings.HasSuffix(r, "/..")
}

// Check fills in the default channel, and refuses values agls can't use.
func (u *UpdateConfig) Check() error {
	if u.Channel == "" {
		u.Channel = ChannelRelease
	}
	if !slices.Contains(Channels, u.Channel) {
		return fmt.Errorf("[update] channel must be %q, %q or %q, not %q", ChannelRelease, ChannelRC, ChannelDev, u.Channel)
	}
	for _, r := range []struct{ key, value string }{{"rc_repo", u.RCRepo}, {"dev_repo", u.DevRepo}} {
		if r.value != "" && !validRepo(r.value) {
			return fmt.Errorf("[update] %s must be a GitHub repo as owner/name, such as acme/agls, not %q", r.key, r.value)
		}
	}
	return nil
}

// The update channels, which are also the tracks a build is on: a channel installs the releases, and its own
// track's builds. The rc and dev tracks don't mix: dev builds are numbered by themselves.
const (
	ChannelRelease = "release" // vX.Y.Z
	ChannelRC      = "rc"      // alpha, beta and rc builds
	ChannelDev     = "dev"     // dev builds
)

var Channels = []string{ChannelRelease, ChannelRC, ChannelDev}

const (
	DefaultRepo = "0xandrewshu/agls"
)
