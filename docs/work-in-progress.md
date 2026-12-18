# Work in progress

Which agents agls supports, and what's rough, untested or missing.

## Supported agents

agls supports **Claude Code** and **Codex**. Claude Code is the better supported: it records which
process runs which session, so agls looks it up. Codex doesn't, so for recent releases agls has to
work it out, and sometimes can't.

| | Claude Code | Codex |
| --- | --- | --- |
| List running agents | Yes | Yes |
| Match an agent to its session | Yes, from Claude Code's own record | Partly: often inferred, and blank if ambiguous |
| Status | Whatever Claude Code records, such as `busy` or `idle` | `busy` or `idle` only |
| Model and version | Yes | Yes, once matched to a session |
| Session name | Yes | No |
| Work with no terminal attached | Listed if it has its own process | Listed while busy, as `"background": true` |
| List and print sessions, running or ended | Yes | Yes |
| Ready-made trace filters (`-k`) | Yes | Yes, but some kinds of tool call may be missing |
| `live-traces` | Yes | Yes, once matched; otherwise the agent is listed with an error |

Other agents, such as Gemini CLI, Cursor or OpenCode, aren't listed. Neither is the Claude desktop
app.

## Known gaps

### Both agents

- **New releases can break things.** agls reads internal files that either tool can change. A field
  may be blank, or an agent may show no session, until agls catches up.
- **Sub-agents** aren't listed, and the ready-made filters leave them out.
- **Other config folders.** `agls sessions` looks only in `~/.claude` and `~/.codex`, or where
  `$CLAUDE_CONFIG_DIR` and `$CODEX_HOME` point for agls itself.

### Claude Code

- An agent using a different config folder from agls is listed without its session, status or model.

### Codex

- **No session before the first message.** Codex has no session file until then.
- **Resumed sessions.** One reopened with `/resume` or the resume picker generally can't be matched.
  `codex resume <id>` can.
- **Switched sessions.** After a switch inside a running terminal, the earlier session ID can still
  show.
- **Two in one directory.** Codex agents started in the same directory within about a minute of each
  other may show no session.

[Where session data comes from](reference.md#where-session-data-comes-from) explains the matching.

## Not fully tested

- **Codex:** listing background sessions, and sessions started with `--no-daemon`, have unit tests
  but no recorded run against a live Codex.
- **Other machines:** `-a` and `-H` were tested with a stand-in for SSH, and an early version against local
  SSH containers. There is no recorded run against a real remote machine yet.

## Platforms

Linux and macOS, on amd64 and arm64. There is no Windows build; use WSL, where agls sees only the
agents running inside it.
