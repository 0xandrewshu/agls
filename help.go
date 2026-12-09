package main

import (
	_ "embed" // for traceRecipes
	"io"
)

// traceRecipes is printed by `jq-recipes`, so the doc is also the command's
// output. It is written for a reader who has only the installed binary.
//
//go:embed docs/trace-recipes.md
var traceRecipes string

const helpText = `aggz lists the Claude Code and Codex agents running on this machine and others,
and prints their transcripts ("traces").

USAGE

  ` + lsSyntax + `
  ` + sessionsSyntax + `
  ` + tracesSyntax + `
  aggz version
  aggz update
  aggz jq-recipes
  aggz help

Flags may come before or after other arguments. Write short flags separately
(-a -j, not -aj).

aggz ls [HOST...]

  Lists this machine and, over SSH, the others: those in the config file
  (~/.config/aggz/config.json), Herdr, Rex and Incus. Naming machines asks only
  those; "local" is this one, and "aggz ls local" uses no SSH. A name that isn't
  known is used as an SSH destination. A machine that fails is a warning on
  stderr; the exit status is non-zero only if none answered.

  -a, --all-columns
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
        aggz ls -f '.status == "busy"'
        aggz ls -f '.host != "local"'
        aggz ls -f '(.model // "") | startswith("claude-")'
      Fields: host, agent_cli, pid, ppid, tty, command, cpu_percent, mem_mb,
      started_at_ms, elapsed_secs, cwd, project_name, git_branch, session_id,
      session_match, background, name, status, model, version, config_root,
      transcript_path, children.

  -t, --timeout DURATION
      The longest to wait for each machine, such as 5s or 1m. Default 20s.

aggz sessions [HOST...]

  Lists every transcript, running or ended, grouped by machine and working
  directory ("project"), newest first. Machines are chosen as for ls. Sub-agent
  transcripts are left out. Other machines need an aggz that has this command.

  -j, -f, -t work as for ls. The fields are: host, agent_cli, session_id, cwd,
  project_name, modified_at_ms, size_bytes, transcript_path.
    aggz sessions -f '.project_name == "aggz"'

  To export, loop over the list (this needs jq installed). A failed copy exits
  non-zero, so remove what it left:
    aggz sessions -j | jq -r '.sessions[] | [.host, .session_id] | @tsv' |
      while IFS="$(printf '\t')" read -r host id; do
        out="$host-$id.jsonl"
        aggz traces -H "$host" "$id" </dev/null > "$out" || rm -f "$out"
      done

aggz traces [SESSION-ID]

  Prints a session's transcript, which is JSON lines, running or ended. Take the
  ID from "aggz sessions". Without one, it picks the agent running in the current
  directory. Transcripts hold whole conversations, including tool output.

  -H, --host HOST
      The machine the session is on, as in the MACHINE column. Default "local".
      Needs a session ID. -o still runs here, so the other machine needs only
      "traces".

  -o, --trace-output-jq EXPR
      Format the transcript with a jq expression. It runs once, on the list of
      all the file's JSON lines (like "jq -s"). Strings it outputs are printed
      as text, other values as JSON. "aggz jq-recipes" has ready-made ones.

aggz jq-recipes
  Prints expressions for "traces -o": the conversation, a shortened
  conversation, and tool calls.

aggz version
  Prints this version and whether there is a newer release.

aggz update
  Installs the latest release over this aggz, if it is newer.

jq itself doesn't need to be installed for -f or -o.
`

func help(args []string, stdout, stderr io.Writer) error {
	return printText("help", "Describe every command and flag.", helpText, args, stdout, stderr)
}

func jqRecipes(args []string, stdout, stderr io.Writer) error {
	return printText("jq-recipes", "Print jq expressions for `aggz traces -o`.", traceRecipes, args, stdout, stderr)
}

func printText(name, about, text string, args []string, stdout, stderr io.Writer) error {
	if err := noArgs(name, about, args, stderr); err != nil {
		return err
	}
	_, err := io.WriteString(stdout, text)
	return err
}
