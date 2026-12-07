# aggz

Lists the Claude Code and Codex agents running on this machine (macOS or Linux).

## Install

While the repo is private, log in once with `gh auth login`. Then this installs
the latest release to `~/.local/bin/aggz`; run it again to update.

```sh
echo "Authorization: Bearer $(gh auth token)" | curl -fsSL -H @- \
  https://raw.githubusercontent.com/0xandrewshu/agls/main/utils/release/external/install.sh | sh
```

To put it on another Linux machine without giving that machine a GitHub token,
download here and send it over SSH (use `arm64` for an ARM machine):

```sh
gh release download -R 0xandrewshu/agls -p aggz_linux_amd64.tar.gz -O - |
  ssh HOST 'mkdir -p ~/.local/bin && tar -xzf - -C ~/.local/bin aggz'
```

[docs/releasing.md](docs/releasing.md) covers options and cutting a release.

## Use

```sh
aggz            # table
aggz --json     # everything, for scripts
aggz --version
```

From a checkout: `go build -o aggz .` and `go test ./...`.

Requires `ps`, plus `lsof` on macOS. `git` is used for branch names if present.

## JSON output

`{"generated_at_ms": ..., "sessions": [...]}`, one entry per agent process, sorted
by PID, followed by any Codex background sessions. Field names follow `abtop --json` where both report the same thing.
Values that aren't known are omitted.

| Field | Meaning |
| --- | --- |
| `agent_cli` | `claude` or `codex` |
| `pid`, `ppid`, `tty`, `command` | the process |
| `cpu_percent`, `mem_mb` | as reported by `ps` |
| `started_at_ms`, `elapsed_secs` | process start and age |
| `cwd`, `project_name`, `git_branch` | working directory |
| `session_match`, `background` | Codex only, see below |
| `session_id`, `name`, `status`, `version`, `model` | the agent's session |
| `config_root`, `transcript_path` | the agent's state on disk |
| `children` | descendant processes (`pid`, `command`, `mem_kb`) |

`command` fields are full argument lists, so they include anything passed on a
command line, such as a `claude -p` prompt. Review before sharing the output.

## Where session data comes from

- **Claude Code**: `~/.claude/sessions/<pid>.json` (or under `$CLAUDE_CONFIG_DIR`
  as set for `aggz`; agents using a different config directory are listed without
  session details). The model comes from the session transcript.
- **Codex**: the `rollout-*.jsonl` session files that processes hold open. Before
  a session's first message there is no file, so no session ID.
  - A Codex that runs its own session (`--no-daemon`, older releases) holds the
    file itself.
  - Newer releases keep sessions in a shared `codex app-server` process, which
    isn't listed as an agent. Nothing records which terminal owns a session, so
    `aggz` matches them by directory and start time, marks the result
    `"session_match": "inferred"`, and leaves it blank when ambiguous. Sessions
    reopened with `/resume` or the resume picker generally can't be matched
    (`codex resume <id>` can). Switching sessions inside a running terminal can
    leave the earlier ID showing.
  - A session still working with no matching terminal is listed with
    `"background": true`; its process fields are the server's. This includes a
    terminal's own session when it couldn't be matched. Idle ones are left out.

These are internal formats of both tools and can change between releases.
