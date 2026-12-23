package main

import (
	"context"
	_ "embed" // for installScript
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	defaultRepo  = "0xandrewshu/agls"
	checkTimeout = 10 * time.Second
)

// installScript is the installer from the README. `update` runs the copy built
// into this binary, so it downloads release files but never a script.
//
//go:embed utils/release/external/install.sh
var installScript string

// updateConfig is [update] in config.toml: which builds `agls update` installs, and from where.
type updateConfig struct {
	// Channel is "release" (the default), "rc" or "dev".
	Channel string `toml:"channel"`
	// RCRepo and DevRepo are the GitHub repos, as owner/name, that the rc and dev channels' builds
	// come from, such as a private one. Empty for agls's own.
	RCRepo  string `toml:"rc_repo"`
	DevRepo string `toml:"dev_repo"`
}

// check fills in the default channel, and refuses values agls can't use.
func (u *updateConfig) check() error {
	if u.Channel == "" {
		u.Channel = channelRelease
	}
	if !slices.Contains(channels, u.Channel) {
		return fmt.Errorf("[update] channel must be %q, %q or %q, not %q", channelRelease, channelRC, channelDev, u.Channel)
	}
	for _, r := range []struct{ key, value string }{{"rc_repo", u.RCRepo}, {"dev_repo", u.DevRepo}} {
		if r.value != "" && !validRepo(r.value) {
			return fmt.Errorf("[update] %s must be a GitHub repo as owner/name, such as acme/agls, not %q", r.key, r.value)
		}
	}
	return nil
}

// updateSettings reads [update] from config.toml. Anything wrong elsewhere in the file is only a
// warning: it can hold settings of a newer agls, and refusing them would block the very update that
// brings it.
func updateSettings(stderr io.Writer) (updateConfig, error) {
	dir, err := configDir()
	if err != nil {
		return updateConfig{}, err
	}
	c, err := loadConfig(dir)
	if err == nil {
		return c.Update, nil
	}
	var only struct {
		Update updateConfig `toml:"update"`
	}
	file := filepath.Join(dir, "config.toml")
	if _, ferr := toml.DecodeFile(file, &only); ferr != nil && !errors.Is(ferr, fs.ErrNotExist) {
		return updateConfig{}, fmt.Errorf("%s: %w", file, ferr)
	}
	if cerr := only.Update.check(); cerr != nil {
		return updateConfig{}, fmt.Errorf("%s: %w", file, cerr)
	}
	_, _ = fmt.Fprintln(stderr, "agls: warning: using only what this agls knows of [update] in the config:", dash(err.Error()))
	return only.Update, nil
}

// newestFor is the newest build that `agls update` installs on channel: the latest release, or the
// channel's own newest build if that's newer. A channel repo that can't be read is an error, beside
// the latest release, which is still returned when it could be read.
func newestFor(ctx context.Context, r *releases, channel string) (build, error) {
	latest, err := r.latest(ctx)
	if err != nil {
		return build{}, err
	}
	if channel == channelRelease {
		return latest, nil
	}
	b, ok, err := r.newest(ctx, channel)
	if err != nil {
		return latest, fmt.Errorf("on the %s channel: %w", channel, err)
	}
	if ok {
		return newestOf(latest, b), nil
	}
	return latest, nil
}

// versionStatus says how the current build compares with the newest one of its channel. unread is
// the channel whose own repo couldn't be read, or "": newest is then only the latest release, and
// `agls update` refuses until it can read that repo, so it isn't suggested.
func versionStatus(newest build, current, own, unread string) string {
	from := ""
	if !strings.EqualFold(newest.Repo, own) {
		from = " (from " + newest.Repo + ")"
	}
	what := "the latest release"
	if newest.Version.prerelease() {
		what = "the newest build on the " + newest.Version.track() + " channel"
	}
	cur, ok := parseVersion(current)
	switch {
	case !ok:
		return "This is a development build. " + upper(what) + " is " + newest.Version.String() + from + "."
	case newest.Version.compare(cur) > 0 && unread != "":
		return "A newer release is out: " + newest.Version.String() + from + ". `agls update` installs it once it can read the " +
			unread + " channel's repository (see the warning)."
	case newest.Version.compare(cur) > 0:
		return "A new version is available: " + newest.Version.String() + from + ". Run `agls update` to install it."
	}
	return "No new version: " + newest.Version.String() + from + " is " + what + "."
}

func upper(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// noArgs parses a command that takes nothing but --help.
func noArgs(name, help string, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls "+name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintf(stderr, "Usage: agls %s\n\n%s\n", name, help) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%s takes no arguments", name)
	}
	return nil
}

const versionHelp = `Print the version and whether there is a newer one on this machine's update channel.

  agls version                   this agls's version, and the channel's newest build
  agls version --list [CHANNEL]  each channel's builds, newest first, and the repo they come
                                 from; CHANNEL is release, rc or dev

A config setting this agls doesn't know, such as a newer one's, is only a warning here.`

// versionCommand prints this build's version and whether its channel has a newer one, or with
// --list, each channel's builds. Failing to find out the newest is only a warning: the version
// was still printed.
func versionCommand(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls version", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintf(stderr, "Usage: agls version [--list [CHANNEL]]\n\n%s\n", versionHelp) }
	list := flags.Bool("list", false, "list each channel's builds")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 1 || flags.NArg() == 1 && !*list {
		return errors.New("version takes no arguments, besides a channel after --list")
	}
	if *list {
		u, err := updateSettings(stderr)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*checkTimeout)
		defer cancel()
		return listBuilds(ctx, newReleases(u), u.Channel, flags.Arg(0), stdout)
	}
	if _, err := fmt.Fprintln(stdout, "agls", version); err != nil {
		return err
	}
	u, err := updateSettings(stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: couldn't check for a new version:", dash(err.Error()))
		return nil
	}
	r := newReleases(u)
	if u.Channel != channelRelease {
		if _, err := fmt.Fprintf(stdout, "Channel: %s (from %s)\n", u.Channel, r.repoOf(u.Channel)); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*checkTimeout)
	defer cancel()
	newest, err := newestFor(ctx, r, u.Channel)
	unread := ""
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: couldn't check for a new version:", dash(err.Error()))
		if newest.Repo == "" {
			return nil
		}
		unread = u.Channel // the latest release was read, and the channel's repo wasn't
	}
	_, err = fmt.Fprintln(stdout, versionStatus(newest, version, r.own, unread))
	return err
}

const updateHelp = `Install the newest build of this machine's update channel over this agls, if it is newer.

  agls update                   the newest build of the channel ("channel" under
                                [update] in config.toml)
  agls update --version V       that build, also an older one, or a prerelease such as
                                v0.3.0-rc.1

"agls version --list" lists each channel's builds.
A config setting this agls doesn't know, such as a newer one's, is only a warning here.`

// update replaces this binary with the newest build of its channel, or a given one.
func update(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls update", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: agls update [--version V]\n\n%s\n", updateHelp)
	}
	want := flags.String("version", "", "install this build")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("update takes no arguments")
	}
	u, err := updateSettings(stderr)
	if err != nil {
		return err
	}
	r := newReleases(u)
	ctx, cancel := context.WithTimeout(context.Background(), 3*checkTimeout)
	defer cancel()
	current, ok := parseVersion(version)
	if !ok {
		return errors.New("this is a development build, so it isn't replaced; install a release (see the README, \"Install\")")
	}
	var target build
	if *want != "" {
		v, ok := parseVersion(*want)
		if !ok {
			return fmt.Errorf("%q isn't a version such as v0.3.0 or v0.3.0-rc.1", *want)
		}
		if target, err = r.get(ctx, v); err != nil {
			return err
		}
		if v == current {
			_, err := fmt.Fprintf(stdout, "agls %s is already installed.\n", version)
			return err
		}
	} else {
		if target, err = newestFor(ctx, r, u.Channel); err != nil {
			return fmt.Errorf("checking for a new version: %w", err)
		}
		if target.Version.compare(current) <= 0 {
			_, err := fmt.Fprintf(stdout, "agls %s is up to date on the %s channel.\n", version, u.Channel)
			return err
		}
	}
	return install(target, r, stdout, stderr)
}

// install runs the built-in installer for b, over the agls that's running.
func install(b build, r *releases, stdout, stderr io.Writer) error {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	// The installer always writes a file called agls.
	if filepath.Base(exe) != "agls" {
		return fmt.Errorf("can't update %s: the file isn't called agls", exe)
	}
	if !r.isOwn(b.Repo) {
		_, _ = fmt.Fprintf(stdout, "Installing agls %s from %s\n", b.Version, b.Repo)
	}
	cmd := exec.Command("sh", "-s")
	cmd.Stdin = strings.NewReader(installScript)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = installEnv(os.Environ(), b, r, filepath.Dir(exe))
	return cmd.Run()
}

// installEnv is the installer's environment for b: environ with the repos set to the ones b was
// chosen from, so that an AGLS_RC_REPO or AGLS_DEV_REPO left in the environment can't send it to
// another, and with the token that read b's repo, if another one did.
func installEnv(environ []string, b build, r *releases, dir string) []string {
	env := slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"AGLS_VERSION", "AGLS_INSTALL_DIR", "AGLS_REPO", "AGLS_RC_REPO", "AGLS_DEV_REPO"}, key)
	})
	env = append(env, "AGLS_VERSION="+b.Version.String(), "AGLS_INSTALL_DIR="+dir, "AGLS_REPO="+r.own,
		"AGLS_RC_REPO="+b.Repo, "AGLS_DEV_REPO="+b.Repo)
	// In the environment, not on a command line, where other users could read it in ps.
	if token := r.theirs[strings.ToLower(b.Repo)]; token != "" {
		env = slices.DeleteFunc(env, func(kv string) bool {
			return strings.HasPrefix(kv, "GH_TOKEN=") || strings.HasPrefix(kv, "GITHUB_TOKEN=")
		})
		env = append(env, "GH_TOKEN="+token)
	}
	return env
}

// listBuilds prints each channel's own builds, or only only's, newest first, with the repo they come
// from. A repo it can't read says so in its part, and the command fails once the rest is printed.
func listBuilds(ctx context.Context, r *releases, mine, only string, stdout io.Writer) error {
	show := channels
	if only != "" {
		if !slices.Contains(channels, only) {
			return fmt.Errorf("no channel %q: it's release, rc or dev", only)
		}
		show = []string{only}
	}
	current, _ := parseVersion(version)
	var failed []string
	for i, ch := range show {
		if i > 0 {
			_, _ = fmt.Fprintln(stdout)
		}
		mark := ""
		if ch == mine {
			mark = "  (this machine's channel)"
		}
		if _, err := fmt.Fprintf(stdout, "%s, from %s%s\n", ch, r.repoOf(ch), mark); err != nil {
			return err
		}
		builds, err := r.list(ctx, ch)
		if err != nil {
			failed = append(failed, ch)
			_, _ = fmt.Fprintf(stdout, "  %s\n", dash(err.Error()))
			continue
		}
		if len(builds) == 0 {
			_, _ = fmt.Fprintln(stdout, "  none")
		}
		for _, b := range builds {
			installed := ""
			if b.Version == current {
				installed = "  (installed)"
			}
			_, _ = fmt.Fprintf(stdout, "  %s%s\n", b.Version, installed)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("couldn't list the %s channel's builds", strings.Join(failed, " and "))
	}
	return nil
}
