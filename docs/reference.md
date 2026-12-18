# agls reference

What `agls help` doesn't cover: how agls finds other machines, its JSON fields, and where its data
comes from. `agls help` describes every command and flag.

## Other machines

`agls agents` lists this machine and uses no SSH. With `-a` it also runs `agls` over SSH on each of
the others at once, and merges the results; the `MACHINE` column says where each agent is (`local`
is this one). `agls sessions -a` needs an `agls` on the other machines that has `sessions`.

SSH runs non-interactively, so each machine needs key login and, apart from VMs found through
Incus, an already-trusted host key. Log in **as the account that runs the agents**: another account
sees their processes but not their sessions or working directories.

Machines come from, in order of precedence (duplicates are asked once):

1. `hosts` in the config file
2. enabled [Herdr](https://herdr.dev) saved machines
3. Rex hosts that have an `ssh://` endpoint
4. running VMs on each `incus` host in the config file

### Config file

The config file is optional: `~/.config/agls/config.json` (or under `$XDG_CONFIG_HOME`).

```json
{
  "herdr": true,
  "rex": true,
  "hosts": [
    {"name": "buildbox"},
    {"name": "laptop", "ssh": "me@laptop.example"}
  ],
  "incus": [
    {"host": "incus-server", "user": "agent", "match": ["claude*"]}
  ]
}
```

- **`herdr`, `rex`**: on by default, and skipped silently if the `herdr` or `rex` command isn't
  installed. agls runs `herdr machine list --json` and `rex hosts --json`. Set either to `false` to
  turn it off.
- **`hosts`**: `ssh` is the SSH destination, by default the `name`.
- **`incus`**: agls runs `incus list` on `host`, then reaches each matching VM by jumping through
  it, as `user`. `identity_file` names a key if SSH needs telling. VM host keys are accepted on
  first sight and kept by VM name in `~/.config/agls/known_hosts`, because rebuilt VMs reuse
  addresses. That means the first connection to a VM isn't protected against someone in the middle,
  so use this only on a network you trust.

### Failures

A machine that fails is reported as a warning and the others are still listed. An unreadable config
file is also a warning, and no machines are found in it or the tools it configures. The exit status
is non-zero only if no machine answered; scripts that need every machine should check `hosts[].ok`.

`agls traces -H HOST` goes straight to one machine. A name no source knows is used as an SSH
destination, even if the config file can't be read.

## JSON output

`agls agents --json` prints
`{"generated_at_ms": ..., "hosts": [{"name", "source", "ok", "error"}], "sessions": [...]}`,
one session per agent process, each with a `host` field. Sessions are grouped by machine and sorted
by PID, followed by that machine's Codex background sessions. Values that aren't known are omitted.

| Field | Meaning |
| --- | --- |
| `host` | the machine, shown as `MACHINE` in the table |
| `agent_cli` | `claude` or `codex` |
| `pid`, `ppid`, `tty`, `command` | the process |
| `cpu_percent`, `mem_mb` | as reported by `ps` |
| `started_at_ms`, `elapsed_secs` | process start and age |
| `cwd`, `project_name`, `git_branch` | working directory |
| `session_match`, `background` | Codex only, see below |
| `session_id`, `name`, `status`, `version`, `model` | the agent's session |
| `config_root`, `transcript_path` | the agent's state on disk |
| `children` | descendant processes (`pid`, `command`, `mem_kb`) |

`command` fields are full argument lists, so they include anything passed on a command line, such as
a `claude -p` prompt. Review before sharing the output.

`-f` runs on each agent's JSON and only filters. To reshape the output, pipe `-j` into `jq`. Unknown
values are absent, so give string functions a default:

```sh
agls agents -a -f '.host != "local"'     # other machines only
agls agents -f '(.model // "") | startswith("claude-")'
```

## Where session data comes from

Finding agents requires `ps`, plus `lsof` on macOS. `git` is used for branch names if present.

- **Claude Code**: `~/.claude/sessions/<pid>.json` (or under `$CLAUDE_CONFIG_DIR` as set for `agls`;
  agents using a different config directory are listed without session details). The model comes from
  the session transcript.
- **Codex**: the `rollout-*.jsonl` session files that processes hold open. Before a session's first
  message there is no file, so no session ID.
  - A Codex that runs its own session (`--no-daemon`, older releases) holds the file itself.
  - Newer releases keep sessions in a shared `codex app-server` process, which isn't listed as an
    agent. Nothing records which terminal owns a session, so `agls` matches them by directory and
    start time, marks the result `"session_match": "inferred"`, and leaves it blank when ambiguous.
    Sessions reopened with `/resume` or the resume picker generally can't be matched
    (`codex resume <id>` can). Switching sessions inside a running terminal can leave the earlier ID
    showing.
  - A session still working with no matching terminal is listed with `"background": true`; its
    process fields are the server's. This includes a terminal's own session when it couldn't be
    matched. Idle ones are left out.

These are internal formats of both tools and can change between releases, so what `agls` reads is
best-effort: after an update of Claude Code or Codex, a field may be blank or an agent may show no
session until `agls` catches up.

## Updates

`agls version` and `agls update` ask GitHub for the latest release, without logging in. If GitHub's
rate limit stops you, export `$GH_TOKEN` or `$GITHUB_TOKEN`. `update` runs the installer, built into
`agls`, and replaces the binary you ran. It leaves development builds alone.
