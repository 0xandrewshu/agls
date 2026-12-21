package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// semver is a release's number: vX.Y.Z, or a prerelease's, such as vX.Y.Z-rc.1. The fourth number is the
// prerelease's stage, below zero so that it comes before vX.Y.Z, where it's 0. The fifth is its build, from 1.
type semver [5]int

// stages are what a prerelease can be, in their order. A dev build is an internal one, below the others.
var stages = []string{"dev", "alpha", "beta", "rc"}

// As bin/release_cli.sh and release.yml check a tag: a number has at most 9 digits.
var versionRe = regexp.MustCompile(`^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})` +
	`(?:-(` + strings.Join(stages, "|") + `)\.([1-9][0-9]{0,8}))?$`)

// parseVersion reads v1.2.3 or v1.2.3-rc.1, also without the v. Anything else, such as a build from source ("dev"),
// isn't a release.
func parseVersion(s string) (semver, bool) {
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return semver{}, false
	}
	var v semver
	for i := range 3 {
		v[i], _ = strconv.Atoi(m[i+1]) //nolint:errcheck // at most 9 digits
	}
	if m[4] != "" {
		v[3] = slices.Index(stages, m[4]) - len(stages)
		v[4], _ = strconv.Atoi(m[5]) //nolint:errcheck // at most 9 digits
	}
	return v, true
}

func (v semver) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v[0], v[1], v[2])
	if v.prerelease() {
		s += fmt.Sprintf("-%s.%d", stages[v[3]+len(stages)], v[4])
	}
	return s
}

// prerelease reports whether v is a dev, alpha, beta or rc build. Nobody gets one without asking for it.
func (v semver) prerelease() bool { return v[3] < 0 }

// compare is negative when v is older than w, and positive when it's newer.
func (v semver) compare(w semver) int { return slices.Compare(v[:], w[:]) }

// The update channels, which are also the tracks a build is on: a channel installs the releases, and its own
// track's builds. The rc and dev tracks don't mix: dev builds are numbered by themselves.
const (
	channelRelease = "release" // vX.Y.Z
	channelRC      = "rc"      // alpha, beta and rc builds
	channelDev     = "dev"     // dev builds
)

var channels = []string{channelRelease, channelRC, channelDev}

// track is which channel's own builds v is.
func (v semver) track() string {
	switch {
	case !v.prerelease():
		return channelRelease
	case stages[v[3]+len(stages)] == "dev":
		return channelDev
	default:
		return channelRC
	}
}

// githubRepo is a GitHub repo as owner/name, with the characters GitHub allows in each.
var githubRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

func validRepo(r string) bool {
	return githubRepo.MatchString(r) && !strings.HasSuffix(r, "/.") && !strings.HasSuffix(r, "/..")
}

// build is one GitHub release, from the repo it was read from.
type build struct {
	Version semver
	Repo    string
}

// githubAPI is where a token may go. GITHUB_API_URL can name any address, so a token is only
// sent to GitHub itself, as install.sh does.
const githubAPI = "https://api.github.com"

// tokenFor returns the token to send to the API at base: the real one for GitHub, none for an
// address someone put in the environment.
func tokenFor(base, token string) string {
	if base != githubAPI {
		return ""
	}
	return token
}

// releases reads agls's builds from GitHub. Releases come only from agls's own repo; the rc and dev
// channels' builds can come from another, such as the private repo they're tried in.
type releases struct {
	api     string
	own     string // the repo releases come from
	rcRepo  string // the rc channel's, or "" for own
	devRepo string // the dev channel's, or "" for own
	// envToken is $GH_TOKEN or $GITHUB_TOKEN, sent to own when set, as install.sh does. Another repo
	// is asked with a token from the first request, envToken or else gh's (ghToken).
	envToken string
	ghToken  func() string
	theirs   map[string]string       // the token another repo answered to
	listed   map[string][]releaseDoc // each repo's list, read once
}

// newReleases reads the environment and [update] of the config.
func newReleases(u updateConfig) *releases {
	base := envOr("GITHUB_API_URL", githubAPI)
	r := &releases{
		api:      base,
		own:      envOr("AGLS_REPO", defaultRepo),
		rcRepo:   u.RCRepo,
		devRepo:  u.DevRepo,
		envToken: tokenFor(base, envOr("GH_TOKEN", os.Getenv("GITHUB_TOKEN"))),
		ghToken:  func() string { return "" },
	}
	if base == githubAPI {
		r.ghToken = ghToken
	}
	return r
}

// repoOf is the repo a channel's own builds come from.
func (r *releases) repoOf(channel string) string {
	switch {
	case channel == channelRC && r.rcRepo != "":
		return r.rcRepo
	case channel == channelDev && r.devRepo != "":
		return r.devRepo
	}
	return r.own
}

func (r *releases) isOwn(repo string) bool { return strings.EqualFold(repo, r.own) }

// errNoToken is the error of a request to a repo besides agls's own, when there's no token to ask it with.
var errNoToken = errors.New("it's read with a token, and none was found: run gh auth login, or set GH_TOKEN")

// statusError is an answer other than 200.
type statusError int

func (s statusError) Error() string {
	return fmt.Sprintf("GitHub answered %d %s", int(s), http.StatusText(int(s)))
}

// explain adds to GitHub's answer about repo what it means for someone who wants a release.
func (r *releases) explain(repo string, err error) error {
	var s statusError
	switch {
	case errors.As(err, &s) && s == http.StatusNotFound && r.isOwn(repo):
		return fmt.Errorf("%w: there's no such release, or the repository is private and needs GH_TOKEN", err)
	case errors.As(err, &s) && s == http.StatusNotFound:
		return fmt.Errorf("%w: there's no such release, or no token found can read %s (GH_TOKEN, GITHUB_TOKEN, then gh's login)", err, repo)
	case errors.As(err, &s) && (s == http.StatusForbidden || s == http.StatusTooManyRequests):
		return fmt.Errorf("%w: GitHub's hourly limit may be used up; try again later, or set GH_TOKEN", err)
	}
	return err
}

// latest is the newest release of agls's own repo. GitHub passes over prereleases itself, as long as
// they're marked as one there.
func (r *releases) latest(ctx context.Context) (build, error) {
	b, err := r.release(ctx, r.own, "latest", "the latest release")
	if err == nil && b.Version.prerelease() {
		return build{}, fmt.Errorf("the latest release of %s is %s, a prerelease that isn't marked as one on GitHub", r.own, b.Version)
	}
	return b, err
}

// get is the build v, from its channel's repo.
func (r *releases) get(ctx context.Context, v semver) (build, error) {
	b, err := r.release(ctx, r.repoOf(v.track()), "tags/"+v.String(), "release "+v.String())
	if err == nil && b.Version != v {
		return build{}, fmt.Errorf("asked GitHub for release %s and got %s", v, b.Version)
	}
	return b, err
}

// list is a channel's own builds in its repo, newest first: of the last 100 that repo published, those
// on the channel's track, without drafts. Another repo so never gives a release.
func (r *releases) list(ctx context.Context, channel string) ([]build, error) {
	repo := r.repoOf(channel)
	docs, err := r.listRepo(ctx, repo)
	if err != nil {
		return nil, err
	}
	var out []build
	for _, d := range docs {
		if v, ok := parseVersion(d.Tag); ok && !d.Draft && v.track() == channel {
			out = append(out, build{v, repo})
		}
	}
	slices.SortFunc(out, func(a, b build) int { return b.Version.compare(a.Version) })
	return out, nil
}

// newest is the newest build of a channel's own track, and false if its repo has none.
func (r *releases) newest(ctx context.Context, channel string) (build, bool, error) {
	all, err := r.list(ctx, channel)
	if err != nil || len(all) == 0 {
		return build{}, false, err
	}
	return all[0], true, nil
}

// releaseDoc is what agls reads of a release in GitHub's answer.
type releaseDoc struct {
	Tag   string `json:"tag_name"`
	Draft bool   `json:"draft"`
}

func (r *releases) listRepo(ctx context.Context, repo string) ([]releaseDoc, error) {
	key := strings.ToLower(repo)
	if docs, ok := r.listed[key]; ok {
		return docs, nil
	}
	body, err := r.fetch(ctx, repo, "/repos/"+repo+"/releases?per_page=100")
	if err != nil {
		return nil, fmt.Errorf("can't list the releases of %s: %w", repo, r.explain(repo, err))
	}
	var docs []releaseDoc
	if err := json.Unmarshal(body, &docs); err != nil {
		return nil, fmt.Errorf("can't read GitHub's list of the releases of %s: %w", repo, err)
	}
	if r.listed == nil {
		r.listed = map[string][]releaseDoc{}
	}
	r.listed[key] = docs
	return docs, nil
}

func (r *releases) release(ctx context.Context, repo, path, what string) (build, error) {
	body, err := r.fetch(ctx, repo, "/repos/"+repo+"/releases/"+path)
	if err != nil {
		return build{}, fmt.Errorf("can't read %s of %s: %w", what, repo, r.explain(repo, err))
	}
	var doc releaseDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return build{}, fmt.Errorf("can't read GitHub's answer about %s: %w", what, err)
	}
	v, ok := parseVersion(doc.Tag)
	if !ok {
		return build{}, fmt.Errorf("%s of %s is called %q, which isn't vX.Y.Z or a prerelease such as vX.Y.Z-rc.1", what, repo, doc.Tag)
	}
	return build{v, repo}, nil
}

// fetch reads path of the API, for repo. agls's own repo is asked as before: with $GH_TOKEN or
// $GITHUB_TOKEN if set, else without one. Another repo, such as a private one, answers 404 without
// a token, so it gets one from the first request: each in turn, until one is answered.
func (r *releases) fetch(ctx context.Context, repo, path string) ([]byte, error) {
	if r.isOwn(repo) {
		return r.get1(ctx, path, r.envToken)
	}
	key := strings.ToLower(repo)
	if token := r.theirs[key]; token != "" {
		return r.get1(ctx, path, token)
	}
	err := errNoToken
	for _, find := range []func() string{func() string { return r.envToken }, r.ghToken} {
		token := find()
		if token == "" {
			continue
		}
		var body []byte
		if body, err = r.get1(ctx, path, token); err == nil {
			if r.theirs == nil {
				r.theirs = map[string]string{}
			}
			r.theirs[key] = token
			return body, nil
		}
		var s statusError
		if !errors.As(err, &s) || s != http.StatusNotFound && s != http.StatusUnauthorized && s != http.StatusForbidden {
			return nil, err
		}
	}
	return nil, err
}

func (r *releases) get1(ctx context.Context, path, token string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.api+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: GitHub, or the user's own override as in install.sh
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() //nolint:errcheck // read-only response
	if res.StatusCode != http.StatusOK {
		return nil, statusError(res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, maxReply))
}

// ghToken is the token that gh has stored, or "" without one.
func ghToken() string {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "auth", "token")
	// With these set, gh prints them instead of its own, and they were tried already.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GH_TOKEN=") || strings.HasPrefix(kv, "GITHUB_TOKEN=")
	})
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// newestOf is the newest of the builds.
func newestOf(builds ...build) build {
	var best build
	for _, b := range builds {
		if best.Repo == "" || b.Version.compare(best.Version) > 0 {
			best = b
		}
	}
	return best
}
