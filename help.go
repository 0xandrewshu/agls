package main

import (
	"io"
)

const helpText = `agls lists the Claude Code and Codex agents running on this machine and others,
and prints their transcripts ("traces").

Usage:
  ` + agentsSyntax + `
  ` + sessionsSyntax + `
  ` + tracesSyntax + `
  ` + liveSyntax + `

Other:
  agls version [--list [CHANNEL]]
  agls update [--version V]
  ` + recipesSyntax + `
  agls help

Flags may come before or after other arguments. Write short flags separately
(-a -j, not -aj).

agls agents

  Lists the agents running on this machine.

  -a, --all-hosts
      Also ask the other machines, over SSH: those in the config file
      (~/.config/agls/config.toml), Herdr and Rex. The MACHINE column says
      where each agent is; "local" is this machine. A machine that fails is a
      warning on stderr; the exit status is non-zero only if none answered.
      "reuse_connections = true" under [network] in the config file makes repeat
      runs faster by leaving SSH connections open for 2 idle minutes, or
      "reuse_connections_duration_seconds".

  -l, --all-columns
      Add the PID and MEM (resident memory) columns to the table. No effect on
      --json, which always has everything.

  -j, --json
      Print JSON instead of a table:
      {"generated_at_ms", "hosts": [{"name", "source", "ok", "error"}],
       "sessions": [...]}

  -f, --filter-jq EXPR
      Keep only the agents for which this jq expression is true. It runs on each
      agent's JSON, so use the field names below, not the column headings.
      select(...) works too. It filters only; it doesn't reshape the output.
      Unknown values are absent, so give string functions a default:
        agls agents -f '.status == "busy"'
        agls agents -a -f '.host != "local"'
        agls agents -f '(.model // "") | startswith("claude-")'
      Fields: host, agent_cli, pid, ppid, tty, command, cpu_percent, mem_mb,
      started_at_ms, elapsed_secs, cwd, project_name, git_branch, session_id,
      session_match, background, name, status, model, version, config_root,
      transcript_path, children.

  -t, --timeout DURATION
      With -a, the longest to wait for each machine, such as 5s or 1m. Default
      20s. A machine that can't be connected to within 5s is given up on sooner.

agls sessions

  Lists every transcript on this machine, running or ended, grouped by machine
  and working directory ("project"), newest first. Sub-agent transcripts are
  left out. With -a, other machines need an agls that has this command.

  -a, -j, -f, -t work as for agents. The fields are: host, agent_cli, session_id,
  cwd, project_name, modified_at_ms, size_bytes, transcript_path.
    agls sessions -f '.project_name == "agls"'

  To export, loop over the list (this needs jq installed). A failed copy exits
  non-zero, so remove what it left:
    agls sessions -a -j | jq -r '.sessions[] | [.host, .session_id] | @tsv' |
      while IFS="$(printf '\t')" read -r host id; do
        out="$host-$id.jsonl"
        agls traces -H "$host" "$id" </dev/null > "$out" || rm -f "$out"
      done

agls traces [SESSION-ID]

  Prints a session's transcript, which is JSON lines, running or ended. Take the
  ID from "agls sessions". Without one, it picks the agent running in the
  current directory. Looks only on this machine, unless given -a or -H.
  Transcripts hold whole conversations, including tool output.

  -a, --all-hosts
      If the session isn't on this machine, look for it on the others. Needs a
      session ID. Asks every machine, so -H is quicker if you know which.

  -H, --host HOST
      The machine the session is on, as in the MACHINE column. Default "local".
      Needs a session ID. -k and -o still run here, so the other machine needs
      only "traces".

  -k, --jq-output-filter-key KEY[,ADDON...]
      Format the transcript with a ready-made filter, which prints JSON lines, then
      any addons, from left to right. Addons pick turns or make it readable text.
      In first_N and last_N, N is a number from 1 to 100.
      "agls jq" lists the keys:
        agls traces -k user SESSION-ID
        agls traces -k full_agents,last_10,format_shell SESSION-ID

  -o, --trace-output-jq EXPR
      Format the transcript with your own jq expression. It runs once, on the
      list of all the file's JSON lines (like "jq -s"). Strings it outputs are
      printed as text, other values as JSON. To start from a ready-made filter,
      save it with "agls jq -o KEY", change it, then:
        agls traces -o "$(cat my-filter.jq)" SESSION-ID
      Keep the double quotes, or the shell splits the script into words. Not with
      -k.

agls live-traces [SESSION-ID...]

  Prints one JSON document with what each running agent on this machine has been
  doing, idle ones included. Name sessions to include only those. By default,
  shows the user's prompts and the agent's replies in the last 10 turns, as
  "-k ` + liveFilter + `" does:
    {"generated_at_ms", "hosts": [{"name", "source", "ok", "error"}],
     "sessions": [{"host", "agent_cli", "session_id", "session_match", "name",
                   "status", "model", "pid", "elapsed_secs", "cwd",
                   "project_name", "git_branch", "transcript_path", "error",
                   "trace": [...]}]}

  "trace" lists what the filter outputs. An agent whose transcript can't be read
  is still listed, with an "error"; the exit status is non-zero if that is all of
  them. The document holds conversations, so review it before sharing.

  -a, -f, -t work as for agents, and -k, -o as for traces:
    agls live-traces -a -k short_agents,last_10
    agls live-traces -f '.status == "busy"'
  With -a, each remote transcript is copied here whole and then filtered, so the
  other machines need only "traces".

agls jq

  Lists the ready-made filters for "traces -k", with a key and a description for
  each. Base filters pick what to show: the user's prompts, the conversation, a
  shortened conversation, or tool calls. Addons follow one, to keep only some
  turns or to format the result. Give at most one of these flags:

  -o, --output-as-jq KEY[,ADDON...]
      Print only the jq script, with any addons joined to it, such as to change it
      for "traces -o".

  -d, --describe KEY
      Print that filter's full description and script.

  -v, --verbose
      Print every filter's full description and script.

agls version
  Prints this version and whether its update channel has a newer one.

  --list [CHANNEL]
      List each channel's builds instead, newest first, and the repository
      they come from; or only CHANNEL's: release, rc or dev.

agls update
  Installs the newest build of this machine's update channel over this agls,
  if it is newer. The channel is "channel" under [update] in the config file:
  "release" (the default), "rc" (also alpha, beta and rc builds) or "dev" (also
  dev builds). The rc and dev builds can come from another repository, such as
  a private one, named by "rc_repo" or "dev_repo" there; it's read with
  $GH_TOKEN, $GITHUB_TOKEN or gh's login.

  --version V
      Install that build instead: an older one, or a prerelease such as
      v0.3.0-rc.1, which comes from its channel's repository.

jq itself doesn't need to be installed for -f, -k or -o.

` + helpTip + `
`

func help(args []string, stdout, stderr io.Writer) error {
	return printText("help", "Describe every command and flag.", helpText, args, stdout, stderr)
}

func printText(name, about, text string, args []string, stdout, stderr io.Writer) error {
	if err := noArgs(name, about, args, stderr); err != nil {
		return err
	}
	_, err := io.WriteString(stdout, text)
	return err
}
