# AGENTS.md

Instructions for coding agents working on agls, a Go command-line tool that lists the Claude Code
and Codex agents running on this machine and, over SSH, on others. Read the README first for what it
does and how it's used.

## Layout

- One Go package at the repository root (`main`), with each file's tests beside it in `*_test.go`.
  `main.go` is the entry point and `agents` listing, `procs.go` finds the processes, `claude.go` and
  `codex.go` read each agent's session state, `sessions.go`, `traces.go` and `live.go` are the
  `sessions`, `trace` and `live` commands, `summary.go` is `agls summary` (`summaryprint.go` prints it, `links.go` finds its links and `jobs.go` its pending jobs), `tui.go` is `agls tui` (`tuiview.go` draws it, `tuiload.go` is its first load, `tuisections.go` the collapsible sections of its list and `tuimarkdown.go` formats messages), `init.go` is `agls init`, `hosts.go`, `remote.go` and `remotetrace.go` reach
  other machines over SSH, `filter.go` runs the jq filters, `update.go` is `agls update` and `agls version`, and
  `releases.go` reads the builds of each update channel from GitHub.
- `help.go` holds the text of `agls help`. Change it when a command or flag changes. All help is wrapped
  by hand at 95 columns, which a test checks.
- `docs/trace-recipes.md` is embedded in the binary (`agls jq`). Its headings keep the form
  `## "KEY", "ALIAS" - DESCRIPTION` (the alias is optional), and a test runs every recipe.
- `docs/config.toml.example` is embedded in the binary. `agls init` writes it without its introduction and
  its last section, the update channels, so keep those two where they are.
- `utils/release/external/install.sh` is embedded in the binary (`agls update`) and fetched by URL by
  users, so don't move it.
- `utils/release/internal/` and `bin/release_cli.sh` cut a release. `docs/releasing.md` has the steps.
- `bin/wt` makes and removes git worktrees beside the repository (`bin/wt help`).
- `utils/git_hooks/` holds the git hooks, `.golangci.yml` the lint rules, `.gitleaks.toml` the secret
  scan.

## Commands

| Command | Does |
| --- | --- |
| `make build` | builds `./agls` |
| `make test` | `go test ./...` |
| `make lint` | `golangci-lint run ./...` |
| `make tools` | installs the pinned lint and secret-scan tools |
| `make hooks` | points git at the hooks in `utils/git_hooks/` |
| `bin/wt add <branch>` | makes a worktree for the branch at `../agls-<branch, camel-cased>` |

Run `make test` and `make lint` before committing. The pre-push hook also runs `go vet`,
`go test -race`, `go mod tidy -diff` and a secret scan.

## Rules for changes

- Use only the standard library and the dependencies in `go.mod`. Check a new dependency's license
  first: MIT, BSD, Apache-2.0 and ISC are fine, copyleft and non-commercial ones are not.
- agls only reads: it runs `ps`, `lsof`, `git` and `ssh`, and reads the agents' own state
  folders. It never changes an agent's files. Keep it that way. The one exception is `agls summary`, and
  `agls tui`, which shows the same: they run `claude` to summarize conversations, only if `enable_ai` is
  on in the config. It's off by default, and nothing else may send a conversation anywhere. It keeps the summaries in agls's own cache folder.
- Transcripts and command lines can hold secrets. `live` leaves out command lines. Don't add
  output that could print one, and never put real transcripts, hostnames or paths in tests: use
  invented ones.
- The Claude Code and Codex file layouts are internal and can change. Treat a parse failure as
  "unknown" and keep listing the other agents.
- Don't commit a secret, a real host name, an address or a home-folder path.
- Keep the README, `docs/reference.md` and `help.go` in step with the behavior they describe. The README
  stays short: details go in `docs/reference.md`.
- Commit messages follow `type(scope): what changed`, such as `fix(cli): sessions, skip empty
  transcripts`. Add a short body for anything not obvious, with how you tested it.

