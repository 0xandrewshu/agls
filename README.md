# agls

Lists the Claude Code and Codex agents running on this machine and on others over
SSH (macOS or Linux).

## Install

While the repo is private, log in once with `gh auth login`. Then this installs
the latest release to `~/.local/bin/agls`; run it again to update.

```sh
echo "Authorization: Bearer $(gh auth token)" | curl -fsSL -H @- \
  https://raw.githubusercontent.com/0xandrewshu/agls/main/utils/release/external/install.sh | sh
```

To put it on another Linux machine without giving that machine a GitHub token,
download here and send it over SSH (use `arm64` for an ARM machine):

```sh
gh release download -R 0xandrewshu/agls -p agls_linux_amd64.tar.gz -O - |
  ssh HOST 'mkdir -p ~/.local/bin && tar -xzf - -C ~/.local/bin agls'
```

[docs/releasing.md](docs/releasing.md) covers options and cutting a release.

## Use

```sh
agls agents               # agents on this machine
agls agents -a            # --all-hosts: on the other machines too, over SSH
agls agents -f '.status == "busy"'   # --filter-jq: only matching agents
agls help                 # every command and flag in detail
agls jq                   # ready-made filters for traces -k, by key
agls version              # this version, and whether there is a newer one
agls update               # install the latest release, if newer
agls sessions             # every transcript here, running or ended, by project
agls sessions -a          # --all-hosts: on the other machines too
agls traces [SESSION-ID]  # print a session's transcript file
agls traces -a ID         # --all-hosts: find it on any machine
agls traces -H HOST ID    # --host: one on the machine named
agls traces -k KEY [ID]   # --jq-output-filter-key: format it, e.g. user,format_shell
agls traces -o EXPR [ID]  # --trace-output-jq: format it with your own jq
agls live-traces          # JSON of each running agent's last 10 turns
agls live-traces -a       # --all-hosts: agents on the other machines too
```

`-l,--all-columns` adds the PID and MEM columns; `-j` prints everything, for scripts.

`-f,--filter-jq EXPR` keeps the agents for which a
[jq](https://jqlang.org) expression is true. It runs on each agent's JSON, so use
the field names under "JSON output", not the column names (the `MACHINE` column is
`host`). `select(...)` works too. It only filters: rows aren't reshaped (pipe
`-j` into `jq` for that). Unknown values are absent, so give string functions a
default:

```sh
agls agents -a -f '.host != "local"'     # other machines only
agls agents -f '(.model // "") | startswith("claude-")'
```

`jq` doesn't need to be installed.

Plain `agls` has no default command: it prints the usage and fails.

`version` and `update` ask GitHub for the latest release, using `$GH_TOKEN`,
`$GITHUB_TOKEN` or `gh auth token` while the repo is private. `update` runs the
installer below, built into `agls`, and replaces the binary you ran. It leaves
development builds alone.

`agls sessions [-a,--all-hosts] [-j,--json] [-f,--filter-jq EXPR] [-t,--timeout 20s]`
lists every transcript on this machine, whether or not its agent still runs,
grouped by machine and working directory, newest first. Sub-agent transcripts are
left out. With `-a`, the other machines need an `agls` that has `sessions`. `agls help` shows a loop that exports what it lists.

`agls traces` prints the raw JSONL transcript of a session, running or ended, on
this machine. `-a,--all-hosts` looks on the others if it isn't here, and
`-H,--host` goes straight to one machine; a name no source knows is used as an
SSH destination. Without an ID it picks the agent running in the current
directory, and lists the IDs if there is more than one. Transcripts hold whole
conversations, including tool output, so review before sharing.

`-k,--jq-output-filter-key KEY[,ADDON...]` formats the transcript with a
ready-made filter instead. A base filter, such as `user` or `tool_calls`, prints
JSON lines. Addons after it keep only some turns (`first_N` or `last_N`, with N
from 1 to 100) or make it readable text:

```sh
agls traces -k full_agents,last_10,format_shell SESSION-ID
```

`agls jq` lists the keys; its `-d,--describe KEY` explains one, and
`-v,--verbose` all of them ([docs/trace-recipes.md](docs/trace-recipes.md)).

`-o,--trace-output-jq EXPR` formats it with your own jq expression, which runs
once, on the list of all the file's JSON lines (like `jq -s`). Strings it outputs
are printed as text. To start from a ready-made filter, save its script with
`agls jq -o,--output-as-jq KEY`, and keep the double quotes when using it:

```sh
agls jq -o user > my-filter.jq
agls traces -o "$(cat my-filter.jq)" SESSION-ID
```

`agls live-traces` prints one JSON document with what each running agent on this
machine has been doing, idle ones included: by default, the prompts and replies of
the last 10 turns. `-a,--all-hosts` adds the other machines, and session IDs limit
it to those. `-f` picks agents as for `agls agents`; `-k` and `-o` choose what to
show, as for `agls traces`. `agls help` describes the document.

```sh
agls live-traces -f '.status == "busy"' -k short_agents,last_10
```

To get a summary, prompt an agent with:

> Run `agls live-traces -k full_agents,last_5` to summarize what we've been
> working on.

From a checkout: `go build -o agls .` and `go test ./...`.
Once per clone, `make tools hooks` turns on the
[git hooks](utils/git_hooks/README.md).

Requires `ps`, plus `lsof` on macOS. `git` is used for branch names if present.

## Other machines

`agls agents [-a,--all-hosts] [-l,--all-columns] [-j,--json] [-f,--filter-jq EXPR] [-t,--timeout 20s]`
lists this machine and uses no SSH. With `-a` it also runs `agls` over SSH on each
of the others at once, and merges the results; the `MACHINE` column says where
each agent is (`local` is this one). Other machines need `agls` installed (see
"Install").

SSH runs non-interactively, so each machine needs key login and, apart from VMs
found through Incus, an already-trusted host key.

Log in **as the account that runs the agents**. Another account sees their
processes but not their sessions or working directories.

Machines come from, in order of precedence (duplicates are asked once):

1. `hosts` in the config file
2. enabled [Herdr](https://herdr.dev) saved machines
3. Rex hosts that have an `ssh://` endpoint
4. running VMs on each `incus` host in the config file

The config file is optional: `~/.config/agls/config.json` (or under
`$XDG_CONFIG_HOME`). Herdr and Rex are on unless set to `false`.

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

For `incus`, `agls` runs `incus list` on `host`, then reaches each matching VM by
jumping through it, as `user`. `identity_file` names a key if SSH needs telling.
VM host keys are accepted on first sight and kept by VM name in
`~/.config/agls/known_hosts`, because rebuilt VMs reuse addresses.

A machine that fails is reported as a warning and the others are still listed.
An unreadable config file is also a warning, and no machines are found in it or
the tools it configures; a host named with `traces -H` is still tried.
The exit status is non-zero only if no machine answered; scripts that need every
machine should check `hosts[].ok`.

## JSON output

`agls agents --json` prints
`{"generated_at_ms": ..., "hosts": [{"name", "source", "ok", "error"}], "sessions": [...]}`,
one session per agent process, each with a `host` field. Sessions are grouped by
machine and sorted by PID, followed by that machine's Codex background sessions.
Field names follow `abtop --json` where both report the same thing.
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
  as set for `agls`; agents using a different config directory are listed without
  session details). The model comes from the session transcript.
- **Codex**: the `rollout-*.jsonl` session files that processes hold open. Before
  a session's first message there is no file, so no session ID.
  - A Codex that runs its own session (`--no-daemon`, older releases) holds the
    file itself.
  - Newer releases keep sessions in a shared `codex app-server` process, which
    isn't listed as an agent. Nothing records which terminal owns a session, so
    `agls` matches them by directory and start time, marks the result
    `"session_match": "inferred"`, and leaves it blank when ambiguous. Sessions
    reopened with `/resume` or the resume picker generally can't be matched
    (`codex resume <id>` can). Switching sessions inside a running terminal can
    leave the earlier ID showing.
  - A session still working with no matching terminal is listed with
    `"background": true`; its process fields are the server's. This includes a
    terminal's own session when it couldn't be matched. Idle ones are left out.

These are internal formats of both tools and can change between releases.
