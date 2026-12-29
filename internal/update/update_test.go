package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agls/internal/config"
)

func mustVersion(t *testing.T, s string) semver {
	t.Helper()
	v, ok := parseVersion(s)
	if !ok {
		t.Fatalf("parseVersion(%q) failed", s)
	}
	return v
}

func TestParseVersion(t *testing.T) {
	// Oldest first.
	order := []string{
		"v0.9.0", "v0.10.0-dev.1", "v0.10.0-dev.2", "v0.10.0-alpha.1", "v0.10.0-beta.1",
		"v0.10.0-rc.1", "v0.10.0-rc.10", "v0.10.0", "v1.0.0",
	}
	for i := 1; i < len(order); i++ {
		if mustVersion(t, order[i-1]).compare(mustVersion(t, order[i])) >= 0 {
			t.Errorf("%s isn't older than %s", order[i-1], order[i])
		}
	}
	for _, s := range order {
		if got := mustVersion(t, s).String(); got != s {
			t.Errorf("String() = %s, want %s", got, s)
		}
	}
	if got := mustVersion(t, "1.2.3-rc.4").String(); got != "v1.2.3-rc.4" {
		t.Errorf("without v: %s", got)
	}
	for _, bad := range []string{"dev", "v1.2", "v1.2.3.4", "v01.2.3", "v1.2.3-rc.0", "v1.2.3-rc", "v1.2.3-pre.1", "v1.2.3-rc.1x", "v1234567890.0.0"} {
		if _, ok := parseVersion(bad); ok {
			t.Errorf("parseVersion(%q) took it", bad)
		}
	}
}

func TestTrack(t *testing.T) {
	for v, want := range map[string]string{
		"v1.0.0": config.ChannelRelease, "v1.0.0-rc.1": config.ChannelRC, "v1.0.0-beta.2": config.ChannelRC,
		"v1.0.0-alpha.1": config.ChannelRC, "v1.0.0-dev.3": config.ChannelDev,
	} {
		if got := mustVersion(t, v).track(); got != want {
			t.Errorf("%s: track %s, want %s", v, got, want)
		}
	}
}

func TestVersionStatus(t *testing.T) {
	const own = "acme/agls"
	for _, c := range []struct{ newest, repo, current, unread, want string }{
		{"v0.2.0", own, "v0.1.0", "", "A new version is available: v0.2.0. Run"},
		{"v0.10.0", own, "v0.9.0", "", "A new version is available"}, // numbers, not text
		{"v0.1.0", own, "v0.1.0", "", "No new version: v0.1.0 is the latest release."},
		{"v0.1.0", own, "v0.2.0", "", "No new version"},
		{"v0.1.0", own, "v0.2.0-rc.1", "", "No new version"},
		{"v0.2.0", own, "v0.2.0-rc.1", "", "A new version is available"},
		{"v0.1.0", own, "dev", "", "This is a development build. The latest release is v0.1.0."},
		{"v0.2.0-rc.2", "acme/agls-dev", "v0.2.0-rc.1", "", "A new version is available: v0.2.0-rc.2 (from acme/agls-dev)."},
		{"v0.2.0-rc.2", "acme/agls-dev", "v0.2.0-rc.2", "", "is the newest build on the rc channel."},
		{"v0.2.0", own, "v0.1.0", "rc", "A newer release is out: v0.2.0. `agls update` installs it once it can read the rc channel's repository"},
		{"v0.1.0", own, "v0.1.0", "rc", "No new version: v0.1.0 is the latest release."},
	} {
		got := versionStatus(build{mustVersion(t, c.newest), c.repo}, c.current, own, c.unread)
		if !strings.Contains(got, c.want) {
			t.Errorf("versionStatus(%s, %s) = %q, want %q", c.newest, c.current, got, c.want)
		}
	}
}

func TestTokenFor(t *testing.T) {
	for _, c := range []struct{ base, want string }{
		{"https://api.github.com", "secret"},
		{"http://127.0.0.1:8080", ""},
		{"https://api.github.com.evil.example", ""},
		{"https://api.github.com/", ""},
		{"", ""},
	} {
		if got := tokenFor(c.base, "secret"); got != c.want {
			t.Errorf("tokenFor(%q) = %q, want %q", c.base, got, c.want)
		}
	}
}

func TestUpdateConfigCheck(t *testing.T) {
	var u config.UpdateConfig
	if err := u.Check(); err != nil || u.Channel != config.ChannelRelease {
		t.Errorf("empty: %v, channel %q", err, u.Channel)
	}
	for _, good := range []config.UpdateConfig{
		{Channel: "rc", RCRepo: "acme/agls-dev"},
		{Channel: "dev", DevRepo: "acme/agls.dev_2"},
	} {
		if err := good.Check(); err != nil {
			t.Errorf("%+v: %v", good, err)
		}
	}
	for _, bad := range []config.UpdateConfig{
		{Channel: "beta"},
		{RCRepo: "acme"},
		{RCRepo: "acme/agls/x"},
		{DevRepo: "acme/.."},
		{DevRepo: "-acme/agls"},
		{DevRepo: "https://github.com/acme/agls"},
	} {
		if err := bad.Check(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// A config with settings of a newer agls must not block the update to it.
func TestUpdateSettings(t *testing.T) {
	for _, c := range []struct {
		name, config string
		channel      string // "" for an error
		warning      string
	}{
		{"no file", "", "release", ""},
		{"all known", "[update]\nchannel = \"dev\"\ndev_repo = \"acme/agls\"\n[summary]\nenable_ai = true", "dev", ""},
		{"a new section", "[future]\nx = 1\n[update]\nchannel = \"dev\"\ndev_repo = \"acme/agls\"", "dev", `"future"`},
		{"a new setting in update", "[update]\nchannel = \"rc\"\nmirror = \"x\"", "rc", "mirror"},
		{"a new type elsewhere", "always_all_hosts = \"yes\"\n[update]\nchannel = \"rc\"", "rc", "always_all_hosts"},
		{"a bad channel", "[future]\nx = 1\n[update]\nchannel = \"nope\"", "", ""},
		{"not TOML", "[update\nchannel", "", ""},
	} {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		if c.config != "" {
			writeFile(t, filepath.Join(dir, "agls", "config.toml"), c.config)
		}
		var errs bytes.Buffer
		u, err := updateSettings(&errs)
		if (err != nil) != (c.channel == "") || u.Channel != c.channel {
			t.Errorf("%s: %+v, %v", c.name, u, err)
		}
		if u.Channel == "dev" && u.DevRepo != "acme/agls" {
			t.Errorf("%s: dev repo %q", c.name, u.DevRepo)
		}
		if (errs.Len() > 0) != (c.warning != "") || !strings.Contains(errs.String(), c.warning) {
			t.Errorf("%s: warning %q, want %q", c.name, &errs, c.warning)
		}
	}
}

// fakeGitHub answers for two repos: acme/agls, public, and acme/agls-dev, which answers 404
// without the token "secret", as a private repo does.
func fakeGitHub(t *testing.T) *httptest.Server {
	t.Helper()
	repos := map[string][]string{
		"acme/agls":     {"v0.2.0", "v0.1.0", "v0.3.0-rc.1", "v0.2.0-dev.1"},
		"acme/agls-dev": {"v0.3.0-rc.2", "v0.3.0-rc.1", "v0.3.0-dev.4", "v9.0.0", "not-a-version"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		path := strings.ToLower(r.URL.Path) // as GitHub, which ignores case in names
		var repo string
		for name := range repos {
			if strings.HasPrefix(path, "/repos/"+name+"/") {
				repo = name
			}
		}
		switch {
		case repo == "acme/agls" && auth != "":
			t.Errorf("the public repo was sent a token: %s", r.URL)
		case repo == "acme/agls-dev" && auth != "Bearer secret":
			http.NotFound(w, r)
			return
		case repo == "":
			http.NotFound(w, r)
			return
		}
		type doc struct {
			Tag   string `json:"tag_name"`
			Draft bool   `json:"draft"`
		}
		rest := strings.TrimPrefix(path, "/repos/"+repo+"/releases")
		var answer any
		switch {
		case rest == "":
			var all []doc
			for _, tag := range repos[repo] {
				all = append(all, doc{Tag: tag})
			}
			answer = append(all, doc{Tag: "v99.0.0-rc.1", Draft: true})
		case rest == "/latest":
			answer = doc{Tag: repos[repo][0]}
		case strings.HasPrefix(rest, "/tags/"):
			tag := strings.TrimPrefix(rest, "/tags/")
			for _, have := range repos[repo] {
				if have == tag {
					answer = doc{Tag: tag}
				}
			}
		}
		if answer == nil {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fakeReleases(api string, u config.UpdateConfig, token string) *releases {
	return &releases{
		api: api, own: "acme/agls", rcRepo: u.RCRepo, devRepo: u.DevRepo,
		ghToken: func() string { return token },
	}
}

func TestChannels(t *testing.T) {
	srv := fakeGitHub(t)
	ctx := context.Background()
	for _, c := range []struct {
		u    config.UpdateConfig
		want string
		repo string
	}{
		{config.UpdateConfig{Channel: config.ChannelRelease, RCRepo: "acme/agls-dev"}, "v0.2.0", "acme/agls"},
		{config.UpdateConfig{Channel: config.ChannelRC, RCRepo: "acme/agls-dev"}, "v0.3.0-rc.2", "acme/agls-dev"},
		{config.UpdateConfig{Channel: config.ChannelRC}, "v0.3.0-rc.1", "acme/agls"},                      // the own repo's rc
		{config.UpdateConfig{Channel: config.ChannelDev, RCRepo: "acme/agls-dev"}, "v0.2.0", "acme/agls"}, // v0.2.0-dev.1 is older
		{config.UpdateConfig{Channel: config.ChannelDev, DevRepo: "ACME/agls-dev"}, "v0.3.0-dev.4", "ACME/agls-dev"},
	} {
		got, err := newestFor(ctx, fakeReleases(srv.URL, c.u, "secret"), c.u.Channel)
		if err != nil || got.Version.String() != c.want || got.Repo != c.repo {
			t.Errorf("%+v: got %s from %s (%v), want %s from %s", c.u, got.Version, got.Repo, err, c.want, c.repo)
		}
	}

	// A release from another repo is passed over: v9.0.0 isn't on the rc channel.
	r := fakeReleases(srv.URL, config.UpdateConfig{RCRepo: "acme/agls-dev"}, "secret")
	if _, err := r.get(ctx, mustVersion(t, "v9.0.0")); err == nil {
		t.Error("got a release from another repo")
	}
	if b, err := r.get(ctx, mustVersion(t, "v0.3.0-rc.2")); err != nil || b.Repo != "acme/agls-dev" {
		t.Errorf("get rc: %v from %s", err, b.Repo)
	}

	// Without a token, the private repo can't be read, but the latest release still is.
	r = fakeReleases(srv.URL, config.UpdateConfig{RCRepo: "acme/agls-dev"}, "")
	got, err := newestFor(ctx, r, config.ChannelRC)
	if !errors.Is(err, errNoToken) || got.Version.String() != "v0.2.0" {
		t.Errorf("no token: got %s, %v", got.Version, err)
	}
	// A token that can't read it is a 404, explained.
	r = fakeReleases(srv.URL, config.UpdateConfig{RCRepo: "acme/agls-dev"}, "wrong")
	if _, err := newestFor(ctx, r, config.ChannelRC); err == nil || !strings.Contains(err.Error(), "no token found can read acme/agls-dev") {
		t.Errorf("wrong token: %v", err)
	}
}

func TestInstallEnv(t *testing.T) {
	srv := fakeGitHub(t)
	ctx := context.Background()
	base := []string{"PATH=/bin", "AGLS_RC_REPO=evil/agls", "AGLS_DEV_REPO=evil/agls", "GH_TOKEN=env", "AGLS_VERSION=v9.9.9"}
	get := func(env []string, key string) []string {
		var values []string
		for _, kv := range env {
			if k, v, _ := strings.Cut(kv, "="); k == key {
				values = append(values, v)
			}
		}
		return values
	}

	// The own repo's rc: the repos left in the environment don't apply, and the env token is kept.
	r := fakeReleases(srv.URL, config.UpdateConfig{}, "")
	b, err := r.get(ctx, mustVersion(t, "v0.3.0-rc.1"))
	if err != nil {
		t.Fatal(err)
	}
	env := installEnv(base, b, r, "/opt/bin")
	for key, want := range map[string]string{
		"AGLS_REPO": "acme/agls", "AGLS_RC_REPO": "acme/agls", "AGLS_DEV_REPO": "acme/agls",
		"AGLS_VERSION": "v0.3.0-rc.1", "AGLS_INSTALL_DIR": "/opt/bin", "GH_TOKEN": "env", "PATH": "/bin",
	} {
		if got := get(env, key); len(got) != 1 || got[0] != want {
			t.Errorf("own repo: %s = %v, want %s", key, got, want)
		}
	}

	// Another repo: the token that read it goes to the installer, in place of the one in the environment.
	r = fakeReleases(srv.URL, config.UpdateConfig{RCRepo: "acme/agls-dev"}, "secret")
	if b, err = r.get(ctx, mustVersion(t, "v0.3.0-rc.2")); err != nil {
		t.Fatal(err)
	}
	env = installEnv(base, b, r, "/opt/bin")
	if got := get(env, "AGLS_RC_REPO"); len(got) != 1 || got[0] != "acme/agls-dev" {
		t.Errorf("other repo: AGLS_RC_REPO = %v", got)
	}
	if got := get(env, "GH_TOKEN"); len(got) != 1 || got[0] != "secret" {
		t.Errorf("other repo: GH_TOKEN = %v", got)
	}
}

func TestListBuilds(t *testing.T) {
	srv := fakeGitHub(t)
	saved := Version
	Version = "v0.3.0-rc.1"
	t.Cleanup(func() { Version = saved })

	var out bytes.Buffer
	r := fakeReleases(srv.URL, config.UpdateConfig{RCRepo: "acme/agls-dev"}, "secret")
	if err := listBuilds(context.Background(), r, config.ChannelRC, "", &out); err != nil {
		t.Fatal(err)
	}
	want := `release, from acme/agls
  v0.2.0
  v0.1.0

rc, from acme/agls-dev  (this machine's channel)
  v0.3.0-rc.2
  v0.3.0-rc.1  (installed)

dev, from acme/agls
  v0.2.0-dev.1
`
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}

	out.Reset()
	r = fakeReleases(srv.URL, config.UpdateConfig{RCRepo: "acme/agls-dev"}, "")
	err := listBuilds(context.Background(), r, config.ChannelRelease, "rc", &out)
	if err == nil || !strings.Contains(out.String(), "none was found") || strings.Contains(out.String(), "release, from") {
		t.Errorf("one channel without a token: %v\n%s", err, out.String())
	}
	if err := listBuilds(context.Background(), r, config.ChannelRelease, "beta", &out); err == nil {
		t.Error("took channel beta")
	}
}

// --list belongs to version, and a channel only follows it. These fail before any request.
func TestListFlag(t *testing.T) {
	for _, c := range []struct {
		cmd  func([]string, io.Writer, io.Writer) error
		args []string
		want string
	}{
		{Run, []string{"--list"}, "flag provided but not defined: -list"},
		{Run, []string{"rc"}, "update takes no arguments"},
		{VersionCommand, []string{"rc"}, "besides a channel after --list"},
		{VersionCommand, []string{"--list", "rc", "dev"}, "besides a channel after --list"},
		{VersionCommand, []string{"--list", "beta"}, `no channel "beta"`},
	} {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		err := c.cmd(c.args, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}
