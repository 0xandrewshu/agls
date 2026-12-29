# 🎠 agls - querying agents and traces

agls lists your carousel of Claude Code and Codex agents running on your machines, and prints
what they've been doing.

It's a small, read-only command for engineers who run many agents at once, across terminals,
worktrees and machines.

## The problem

- **Listing agents and reading traces is regularly useful.** Particularly if you're running
  multiple agents, you want to know what's running, and what they did last.
- **It takes the agent a few commands to get there.** A set of commands reduces the thinking
  and intermediate steps the agent has to run to recreate the commands.
- **It's helpful for people too.** Agents, and terminal multiplexers (eg herdr, rex) have
  mechanisms to do this, but it's helpful to have an easy CLI for peopl to use as well.
- **Specifically agents and what they're working on.** There are other tools that can track
  tokens and view full history, but we want a specific focus.

### How agls helps

- **Simple query interface.** Agents, sessions, traces; locally or across machines.
- **Readable traces.** Print any session's transcript, running or ended, raw or formatted.
- **Made for scripts and agents too.** Output as plaintext for the shell, or JSON for
  scripting. JQ filters can be used to filter or transform; custom filters or pre-canned.

## Install

```sh
curl -fsSL https://github.com/0xandrewshu/agls/releases/latest/download/install.sh | sh
```

This installs to `~/.local/bin/agls`. It runs on Linux and macOS, and needs no configuration.

To put it on another Linux machine over SSH (use `arm64` for an ARM machine):

```sh
curl -fsSL https://github.com/0xandrewshu/agls/releases/latest/download/agls_linux_amd64.tar.gz |
  ssh HOST 'mkdir -p ~/.local/bin && tar -xzf - -C ~/.local/bin agls'
```

## Screenshots

`agls agents` lists the running agents:

![agls agents --all-hosts: six agents on three machines, with their status, session ID, branch and directory](docs/screenshots/agents.png)

`agls trace` prints a session's transcript:

![agls trace: the user's prompts and the agent's replies about a flaky test](docs/screenshots/trace.png)

`agls tui` browses what each agent needs from you, full screen, with `enable_ai` on:

![agls tui: the list of agents on the left, and the selected agent's summary on the right](docs/screenshots/tui.png)

[More screenshots](docs/screenshots.md): `sessions`, `live` and `summary`.

## Using agls

| Command | What it does |
| --- | --- |
| `agls agents` | Lists running agents. `-c` for this directory, `-f '.status == "busy"'` to filter. |
| `agls sessions` | Lists transcripts, running or ended. `-s last_active` for the newest first. |
| `agls trace SESSION-ID` | Prints a session's transcript. `-k last_10,fmt_shell` for the last 10 turns, `-r` for the raw file. |
| `agls live` | Shows what running agents are doing, as JSON. `-k user,last_20` for only your prompts. |
| `agls summary` | Lists what each agent needs from you, with links. |
| `agls tui` | Browses the summary and each conversation, full screen. |

- `-a` asks every machine, and `-H HOST` one other. `-j` prints JSON from `agents`, `sessions` and `summary`.
- `-f` takes any [jq](https://jqlang.org) expression on the [JSON fields](docs/reference.md#json-output); you don't need jq.
- With `enable_ai = true` under `[summary]` in the config file, `summary` and `tui` sort agents by what they need, and
  [send excerpts to Anthropic](docs/reference.md#summaries).
- `default_command = "tui"` under `[general]` in the config file makes `agls` alone run that command.

[Commands by use case](docs/commands.md) has more examples, and `agls help` describes every command and flag.

### Other machines

`-a` runs `agls` on each machine over SSH, so each needs `agls` installed and key login, as the
account that runs the agents. `agls init` creates the config file, `~/.config/agls/config.toml`, and prints
a prompt for an AI agent to add your machines to it. Or list them yourself:

```toml
[[hosts]]
name = "buildbox"

[[hosts]]
name = "laptop"
ssh = "me@laptop.example"
```

To make `-a` the default, put `always_all_hosts = true` under `[general]` in that file.

It also finds machines saved in [Herdr](https://herdr.dev) and Rex.
`agls doctor` checks the config file. [docs/config.toml.example](docs/config.toml.example) describes every setting, and the
[reference](docs/reference.md#other-machines) how agls reaches the machines.

## Security

agls only reads, except for `agls update`, which replaces its own binary, and `agls init`, which creates
its config file. If you turn on `enable_ai`, `agls summary` and `agls tui` send excerpts of conversations to Anthropic,
and save the summaries for a day. Transcripts and command lines can hold secrets, so review output before
you share it. See [SECURITY.md](SECURITY.md).

## Development

Needs the Go version in [go.mod](go.mod).

```sh
make tools hooks   # install the pinned tools and the git hooks
make build         # build ./agls
make test lint     # run before each commit
```

Issues are welcome; pull requests are only open to collaborators for now:
[CONTRIBUTING.md](CONTRIBUTING.md).

## Docs

- [Commands](docs/commands.md): what to run for each use case
- [Screenshots](docs/screenshots.md): what each command prints
- [Reference](docs/reference.md): other machines, JSON output, and where the data comes from
- [Supported agents](docs/work-in-progress.md): what works for Claude Code and Codex, and what's
  unfinished
- [Trace filters](docs/trace-recipes.md): each ready-made filter, and writing your own
- [Installing and releasing](docs/releasing.md): install options, and cutting a release

## License

[MIT](LICENSE). agls contains code under other licenses: [NOTICE](NOTICE).
