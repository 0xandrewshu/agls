# 🎠 agls - querying agents and traces

agls lists the Claude Code and Codex agents running on your machines, and prints what they've
been doing.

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

## Using agls

```console
$ agls agents -a
#  MACHINE   AGENT   STATUS  SESSION ID                            BRANCH       CWD
1  local     claude  busy    3f0c7a52-1b7e-4c1d-9a53-6f2f0f9f2d11  feat/search  ~/shop
2  buildbox  claude  idle    b81d24e6-70aa-4e0b-8a36-0c4be1c7a9d4  main         ~/api
```

| When you want to... | Run |
| --- | --- |
| See the agents on this machine | `agls agents` |
| See them on every machine | `agls agents -a` |
| See them on one other machine | `agls agents -H HOST` |
| See only those in this directory | `agls agents -c` |
| See only the busy ones | `agls agents -f '.status == "busy"'` |
| Find a session, running or ended | `agls sessions` |
| See the most recently active first | `agls sessions -s last_active` |
| See full paths, and plain seconds and bytes | `agls sessions -r` |
| Find the live ones in this directory | `agls sessions -c` |
| Read a session in the terminal | `agls trace SESSION-ID` |
| Read only its last 10 turns | `agls trace -k last_10,fmt_shell SESSION-ID` |
| Get its raw transcript | `agls trace -r SESSION-ID` |
| See what every running agent is doing (last 10 turns), as JSON | `agls live` |
| See more turns, or only the user's prompts | `agls live -k last_20`, `agls live -k user,last_20` |
| See what each agent needs from you, one line each, with links | `agls summary` |
| Browse those, with each agent's conversation, full screen | `agls tui` |
| List the ready-made filters for `-k` | `agls jq` |
| Create a config file | `agls init` |
| Update agls | `agls update` |

`agls help` describes every command and flag.

### Tips

- Ask an agent for a summary: "Run `agls live -k full_agents,last_5` to summarize what
  we've been working on." Each entry also includes metadata (eg trace filepath) for additional processing.
- `agls summary` quotes each conversation. To have a model sort them into quick and long asks, set `enable_ai = true` under
  `[summary]` in the config file; that [sends excerpts to Anthropic](docs/reference.md#summaries).
- `-a` and `-H` also work with `sessions`, `trace`, `live` and `summary`, and `-j` prints JSON from
  `agents`, `sessions` and `summary`.
- `-f` takes any [jq](https://jqlang.org) expression on the [JSON fields](docs/reference.md#json-output).
  You don't need jq installed.
- If you find it helpful, consider putting it in your `AGENTS.md`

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

To make `-a` the default, put `always_all_hosts = true` at the top of that file.

It also finds machines saved in [Herdr](https://herdr.dev) and Rex.
[docs/config.toml.example](docs/config.toml.example) describes every setting, and the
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

- [Reference](docs/reference.md): other machines, JSON output, and where the data comes from
- [Supported agents](docs/work-in-progress.md): what works for Claude Code and Codex, and what's
  unfinished
- [Trace filters](docs/trace-recipes.md): each ready-made filter, and writing your own
- [Installing and releasing](docs/releasing.md): install options, and cutting a release

## License

[MIT](LICENSE). agls contains code under other licenses: [NOTICE](NOTICE).
