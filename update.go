package main

import (
	"context"
	_ "embed" // for installScript
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	repo         = "0xandrewshu/agls"
	checkTimeout = 10 * time.Second
)

// installScript is the installer from the README. `update` runs the copy built
// into this binary, so it downloads release files but never a script.
//
//go:embed utils/release/external/install.sh
var installScript string

// parseVersion reads a release tag, vX.Y.Z.
func parseVersion(v string) ([]int, bool) {
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return nil, false
	}
	numbers := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		numbers[i] = n
	}
	return numbers, true
}

// newer reports whether the latest release is higher than the current build.
// known is false if either isn't a release version, such as a "dev" build.
func newer(latest, current string) (yes, known bool) {
	l, lok := parseVersion(latest)
	c, cok := parseVersion(current)
	if !lok || !cok {
		return false, false
	}
	return slices.Compare(l, c) > 0, true
}

// githubToken finds a token as install.sh does: the repo is private.
func githubToken(ctx context.Context) string {
	if t := envOr("GH_TOKEN", os.Getenv("GITHUB_TOKEN")); t != "" {
		return t
	}
	out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// latestRelease asks GitHub for the newest release's tag.
func latestRelease() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	url := envOr("GITHUB_API_URL", "https://api.github.com") + "/repos/" + repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token := githubToken(ctx); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: GitHub, or the user's own override as in install.sh
	if err != nil {
		return "", err
	}
	defer res.Body.Close() //nolint:errcheck // read-only response
	if res.StatusCode == http.StatusNotFound {
		return "", errors.New("GitHub says not found; the repo is private, so run `gh auth login` or set GH_TOKEN")
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s", res.Status)
	}
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxReply)).Decode(&release); err != nil {
		return "", err
	}
	if _, ok := parseVersion(release.Tag); !ok {
		return "", fmt.Errorf("unexpected release tag %q", release.Tag)
	}
	return release.Tag, nil
}

// versionStatus says how the current build compares with the latest release.
func versionStatus(latest, current string) string {
	switch yes, known := newer(latest, current); {
	case !known:
		return "This is a development build. The latest release is " + latest + "."
	case yes:
		return "A new version is available: " + latest + ". Run `agls update` to install it."
	}
	return "No new version: " + latest + " is the latest release."
}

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

// versionCommand prints this build's version and whether there is a newer one.
// Failing to find out is only a warning: the version was still printed.
func versionCommand(args []string, stdout, stderr io.Writer) error {
	if err := noArgs("version", "Print the version and whether there is a newer release.", args, stderr); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(stdout, "agls", version); err != nil {
		return err
	}
	latest, err := latestRelease()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: couldn't check for a new version:", dash(err.Error()))
		return nil
	}
	_, err = fmt.Fprintln(stdout, versionStatus(latest, version))
	return err
}

// update replaces this binary with the latest release, if that is newer.
func update(args []string, stdout, stderr io.Writer) error {
	if err := noArgs("update", "Install the latest release over this agls, if it is newer.", args, stderr); err != nil {
		return err
	}
	if _, ok := parseVersion(version); !ok {
		return errors.New("this is a development build, so it isn't replaced; install a release (see the README, \"Install\")")
	}
	latest, err := latestRelease()
	if err != nil {
		return fmt.Errorf("checking for a new version: %w", err)
	}
	if yes, _ := newer(latest, version); !yes {
		_, err := fmt.Fprintf(stdout, "agls %s is up to date.\n", version)
		return err
	}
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
	cmd := exec.Command("sh", "-s")
	cmd.Stdin = strings.NewReader(installScript)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = append(os.Environ(), "AGLS_VERSION="+latest, "AGLS_INSTALL_DIR="+filepath.Dir(exe))
	return cmd.Run()
}
