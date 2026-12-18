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

Other:
  agls version
  agls update
  ` + recipesSyntax + `
  agls help

Flags may come before or after other arguments. Write short flags separately
(-a -j, not -aj).

agls agents

  Lists the agents running on this machine.

  -a, --all-hosts
      Also ask the other machines, over SSH: those in the config file
      (~/.config/agls/config.json), Herdr, Rex and Incus. The MACHINE column says
      where each agent is; "local" is this machine. A machine that fails is a
      warning on stderr; the exit status is non-zero only if none answered.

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
      20s.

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

  -k, --jq-output-filter-key KEY
      Format the transcript with a ready-made filter. "agls jq" lists the keys:
        agls traces -k user SESSION-ID

  -o, --trace-output-jq EXPR
      Format the transcript with your own jq expression. It runs once, on the
      list of all the file's JSON lines (like "jq -s"). Strings it outputs are
      printed as text, other values as JSON. To start from a ready-made filter,
      save it with "agls jq -o KEY", change it, then:
        agls traces -o "$(cat my-filter.jq)" SESSION-ID
      Keep the double quotes, or the shell splits the script into words. Not with
      -k.

agls jq

  Lists the ready-made filters for "traces -k", with a key and a description for
  each: only the user's prompts, the conversation, a shortened conversation, and
  tool calls. Give at most one of these flags:

  -o, --output-as-jq KEY
      Print only that filter's jq script, such as to change it for "traces -o".

  -d, --describe KEY
      Print that filter's full description and script.

  -v, --verbose
      Print every filter's full description and script.

agls version
  Prints this version and whether there is a newer release.

agls update
  Installs the latest release over this agls, if it is newer.

jq itself doesn't need to be installed for -f, -k or -o.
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
