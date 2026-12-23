# agls reference

What `agls help` doesn't cover: how agls finds other machines, its JSON fields, and where its data
comes from. `agls help` describes every command and flag.

## Other machines

`agls agents` lists this machine and uses no SSH, unless
[`always_all_hosts`](#always-asking-every-machine) is on. With `-a` it also runs `agls` over SSH on
each of the others at once, and merges the results; the `MACHINE` column says where each agent is
(`local` is this one). `agls sessions -a` needs an `agls` on the other machines that has `sessions`.

SSH runs non-interactively, so each machine needs key login and an already-trusted host key.
Log in **as the account that runs the agents**: another account sees their processes but not their
sessions or working directories.

Machines come from, in order of precedence (duplicates are asked once):

1. `hosts` in the config file
2. enabled [Herdr](https://herdr.dev) saved machines
3. Rex hosts that have an `ssh://` endpoint

### Config file

The config file is optional: `~/.config/agls/config.toml` (or under `$XDG_CONFIG_HOME`).
[config.toml.example](config.toml.example) describes every setting and its default.

`agls init` creates the file from that example, without the update channels, which only those who try out
prereleases need. It asks two questions, where Enter means no:

1. Do you have remote machines? If so, it ends with a prompt that you can give an AI agent to add them.
2. May Claude write [summaries](#summaries)? Codex can't yet.

Without a terminal it asks nothing and uses the defaults. It never changes a file that's already there.

#### Moving from config.json

agls up to v0.9.0 read `config.json`. It's no longer read: if it's the only config file, agls warns
and asks no other machines. For example, this `config.json`:

```json
{
  "rex": false,
  "hosts": [{"name": "laptop", "ssh": "me@laptop.example"}]
}
```

becomes this `config.toml`, with `herdr` and `rex` under `[discovery]`:

```toml
[[hosts]]
name = "laptop"
ssh = "me@laptop.example"

[discovery]
rex = false
```

The `incus` setting is gone: list those VMs under `hosts`, with any jump host set in
`~/.ssh/config`.

### Always asking every machine

With this at the top of the config file, above any `[section]`, agls acts as if `-a` were given to
`agents`, `sessions`, `trace`, `live` and `summary`:

```toml
always_all_hosts = true
```

- `-a=false` (or `--all-hosts=false`) asks only this machine, for one run.
- `-H HOST` asks only that machine, for one run.
- `-c` (the current directory) always stays on this machine, and is an error with `-a` or `-H`.
- `agls trace` uses it only with a session ID and without `-H`. It still looks on this machine
  first, and asks the others only if the session isn't here.
- It applies to commands run on this machine. When another machine's `agls` asks this one, it answers
  only for itself, so machines that all have the setting don't ask each other in circles.
- **Update a machine's agls before turning it on there.** One from before this setting ignores a
  config file that has it, machines included.
- An older agls can't say that it wants only one machine, so agls guesses: run over SSH without a
  terminal, as exactly `agls agents --json`, `agls sessions --json` or `agls traces SESSION-ID`, it
  ignores the setting and says so on stderr. If that's your own script, add `-a`.
- **Before going back to an older agls,** remove the line, even if it's `false`. The older one ignores
  the whole file over it, so it asks no other machines, and up to v0.11.0 its `agls update` stops with an
  error.

### Connections

Most of the time `agls agents -a` takes is spent logging in to each machine, about half a second. agls
closes its connections when it's done.

The settings `reuse_connections` and `reuse_connections_duration_seconds` under `[network]`, which kept
them open between runs, are gone: any program running as you could use an open connection without your
SSH key. A config file that still has them works, with a warning. Remove them, and the empty folder
`~/.config/agls/ssh`.

### Failures

A machine that fails is reported as a warning and the others are still listed. agls waits up to 5
seconds to connect to a machine, and up to `--timeout` (20 seconds) in all for its answer. An
unreadable config file is also a warning, and no machines are found in it or the tools it
configures. The exit status is non-zero only if no machine answered; scripts that need every machine
should check `hosts[].ok`.

`agls trace` shows the conversation as colored text, also when its output isn't a terminal; `-r` prints
the file as it is. `agls traces`, its name in older releases, still works, and older machines use it to
ask this one for a file. They can't say that they want the file as it is, so over SSH without a terminal,
exactly `agls traces SESSION-ID` (or with `--all-hosts=false`) prints it and says so on stderr.

`-H HOST` on `agents`, `sessions`, `trace`, `live` and `summary` goes straight to one machine and leaves out this one. A
name no source knows is used as an SSH destination, even if the config file can't be read.

## Tables

`agls agents` and `agls sessions` list this machine first, then the others in alphabetical order. On
each machine:

- **Agents** are sorted by `CWD`, then session ID.
- **Sessions** are sorted by `PROJECT`, with the most recently active first in each.
  `-s last_active` puts the most recently active first whatever the project, and `-s session_id`
  sorts by ID.

Rows with no known folder come last on their machine. The order is that of the full paths. `#` is the
row's number in this output; to name a session to another command, use its ID.

The exception is `agls trace`. Where several agents run in the current directory, it lists them, and
`agls trace 2` then prints the transcript of number 2 in that list. The numbers can change when an
agent starts or ends, so scripts should use the session ID.

`CWD` and `PROJECT` shorten home folders, and cut each folder above the last to its first letter (two
for a hidden one, such as `.c`). A path still over 35 characters then shows only its first and last 16.
Two different paths can look the same.

| Shown | Means |
| --- | --- |
| `~/shop` | in your home folder, or on another machine, that of the user with your user name |
| `~bob/shop` | in the home folder of `bob`: `/home/bob` or `/Users/bob` (`~root` is `/root`) |
| `~/w/c/shop` | `~/work/clients/shop` |
| `~/w/shop-fronten...a-very-long-name` | a long path, with the middle left out |

`-r` (`--raw`) shows full paths, `UPTIME` and `LAST ACTIVE` in seconds, and `SIZE` in bytes. `--json`
always has full paths and plain numbers.

## JSON output

`agls agents --json` prints
`{"generated_at_ms": ..., "hosts": [{"name", "source", "ok", "error"}], "sessions": [...]}`,
one session per agent process, each with a `host` field. Sessions are in
the table's order (see [Tables](#tables)). Values that aren't known are omitted.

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

`-c` compares `cwd` with the current directory, exactly: agents in its subdirectories don't count.
`agls sessions -c` also keeps only live sessions, those that a running agent has open (`live` in
`agls sessions --json`). For the ended ones too, use:

```sh
agls sessions -j | jq --arg dir "$PWD" '.sessions[] | select(.cwd == $dir)'
```

It's about this machine's current directory, so it can't go with `-a` or `-H`. To find a project's agents
on every machine, use `agls agents -a -f '.project_name == "NAME"'`.

`agls sessions -c` fails if agls can't tell which sessions are live, because it can't list the running
agents or the open files of a running Codex. Without `-c`, `live` is left out where it isn't known, and
that machine's `hosts[].live_error` says why.

`-f` runs on each agent's JSON and only filters. To reshape the output, pipe `-j` into `jq`. Unknown
values are absent, so give string functions a default:

```sh
agls agents -a -f '.host != "local"'     # other machines only
agls agents -f '(.model // "") | startswith("claude-")'
```

## Summaries

`agls summary` prints a few lines per running agent, those waiting for you first:

```console
$ agls summary
2 agents: 1 waiting, 1 working

WAITING  api · local · fix/login · claude · last active 6m ago
  Doing  Fixing the login redirect loop; tests pass
  Needs  Pick whether old sessions are kept or signed out

WORKING  docs-site · local · main · codex · last active 8s ago
  Doing  Replacing the search index
```

That is with a model, which is off by default. To turn it on:

```toml
[summary]
enable_ai = true
```

- **What it sends:** for each running agent, its machine's name, status, project and branch, and the first turn and last
  3 of its conversation, with long messages cut. Tool calls and their results are left out. It goes to
  Anthropic, also for Codex agents and those on other machines, and isn't checked for secrets.
- **How:** several runs of `claude -p` at once, each for about 5 agents, with the `haiku` model, no tools and no saved session.
  It uses that command's login and quota, or an API key if you've set one up. It needs a Claude Code that
  has `--safe-mode`.
- **As JSON:** `agls summary --json` prints the same agents in the same order (see
  [below](#summaries-as-json)).
- **Saved summaries:** each is kept in `~/.cache/agls/summaries.json` (`$XDG_CACHE_HOME/agls`, or
  `~/Library/Caches/agls` on macOS), which only your account can read. It's used again until that
  conversation, or the agent's status or branch, changes. Each run of `agls summary` deletes those not
  used for a day, also with `enable_ai` off. To have them all written anew, delete the file.
- **Off, or if `claude` fails,** the lines are `Asked`, your last prompt, and `Said`, the last line of the
  agent's reply to it. An agent waiting for an answer then shows as `IDLE`, like one that's done.
- **On a terminal,** a line on stderr shows how far it is, and the headings have colors, unless
  `$NO_COLOR` is set. The time goes from green, for the last 5 minutes, to grey, for over a day ago.
- **"Last active"** is when the transcript was last written to, as in `agls sessions`. It's left out if it
  isn't known.
- **Time:** mostly the model writing: about 3 seconds for 20 agents with
  something new. Other machines filter their
  transcripts before sending them, if their agls has `-k`; an older one sends whole files, which is
  slower. A transcript that takes over 30 seconds is given up on, and its agent listed with a note.
- **A summary can be wrong.** Check with `agls trace` before acting on one.
- **Update every agls that reads the config file first.** One from before this setting ignores the whole
  file over it, machines included.

### Summaries as JSON

`agls summary --json` prints one entry per running agent, in the document that `agls agents --json` uses:

```json
{
  "generated_at_ms": 1700000000000,
  "hosts": [{"name": "local", "source": "local", "ok": true}],
  "sessions": [
    {
      "agent": {
        "host": "local", "agent_cli": "claude", "model": "claude-opus-5-6", "status": "idle",
        "pid": 4242, "elapsed_secs": 7500,
        "cwd": "/work/api", "project_name": "api", "git_branch": "fix/login"
      },
      "session": {
        "session_id": "3f0c7a52-1b7e-4c1d-9a53-6f2f0f9f2d11",
        "transcript_path": "/state/3f0c7a52-1b7e-4c1d-9a53-6f2f0f9f2d11.jsonl",
        "size_bytes": 482113,
        "modified_at_ms": 1699999640000
      },
      "state": "waiting",
      "doing": "Fixing the login redirect loop; tests pass",
      "needs": "Pick whether old sessions are kept or signed out"
    }
  ]
}
```

- **Fields** mean the same as [above](#json-output), and values that aren't known are omitted.
  `size_bytes` is the whole transcript file.
- **`state`** is the heading in lower case, such as `waiting`, `idle` or `working`; `status` is what the
  agent itself records.
- **`doing` and `needs`** are there only if a model wrote them, and `needs` is `""` if the agent needs
  nothing. Otherwise `asked` and `said` are there instead, once there are messages.
- **`error`** says why a conversation couldn't be read.
- `-f` sees each agent as `agls agents --json` shows it, so `.status`, not `.agent.status`.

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

```sh
agls update                         # install the newest build of the channel
agls update --version v0.3.0-rc.1   # that one, also an older one or a prerelease
agls version --list                 # each channel's builds, newest first, and their repository
agls version --list rc              # only the rc channel's: release, rc or dev
```

### Channels

`channel` under `[update]` in the config file says which builds `agls update` installs, and which
`agls version` compares with:

| Channel | `agls update` installs the newest of |
| --- | --- |
| `release` | the releases (the default) |
| `rc` | the releases, and the alpha, beta and rc builds of `rc_repo` |
| `dev` | the releases, and the dev builds of `dev_repo` |

```toml
[update]
channel = "rc"
rc_repo = "acme/agls-dev"   # where the prereleases are tried, such as a private repository
```

- **Releases come only from agls's own repository,** and each repository gives only its own kind of
  build, so another repository can never send a release.
- **Without `rc_repo` or `dev_repo`** it's agls's own repository.
- **Another repository is read with a token** from the first request, since a private one answers
  404 without one: `$GH_TOKEN`, else `$GITHUB_TOKEN`, else the one `gh` has stored.
- **The rc and dev builds don't mix:** dev builds are numbered by themselves, and each channel goes
  on to the release they come before. A machine with a prerelease, on any channel, takes the next
  release with `agls update`.
- **When the channel's repository can't be read,** such as without a token, `agls update` stops
  and installs nothing, also when a newer release is out. `agls version` warns, and still says
  whether a newer release is out, without suggesting `agls update`.
- **Nothing updates by itself:** agls changes only with `agls update`.
- **A setting that this agls doesn't know,** such as one of a newer agls, is only a warning to `agls update`
  and `agls version`. Up to v0.11.0 it stops `agls update`: take the setting out for the update, or run the
  [installer](releasing.md#install-options), which doesn't read the config file.
- **An agls from before channels** doesn't know `[update]`, warns that it's an unknown setting, and
  ignores the whole config file, machines included. Update every agls that reads the file first.
