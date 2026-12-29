package main

import (
	"flag"
	"fmt"
	"io"

	"agls/internal/tui"

	"agls/internal/summary"

	"agls/internal/trace"

	"agls/internal/remote"
)

const helpText = `agls lists the Claude Code and Codex agents running on this machine and others, and prints
their transcripts ("traces").

Usage:
  ` + remote.AgentsSyntax + `
  ` + trace.SessionsSyntax + `
  ` + trace.TracesSyntax + `
  ` + trace.LiveSyntax + `
  ` + summary.Syntax + `
  ` + tui.Syntax + `

Other:
  ` + initSyntax + `
  ` + configSyntax + `
  agls doctor
  agls version [--list [CHANNEL]]
  agls update [--version V]
  ` + trace.RecipesSyntax + `
  agls help

Flags may come before or after other arguments. Write short flags separately (-a -j, not -aj).

Without arguments, agls prints a short usage message, or runs the command that
"default_command" under [general] in the config file (~/.config/agls/config.toml) names:
agents, sessions, trace, live, summary or tui. Flags need the command: "agls tui -a", not
"agls -a".

agls agents

  Lists the agents running on this machine, sorted by machine (this one first) and CWD.
  "#" is the row's number. CWD shows your home folder as "~" and another user's as "~name",
  and only the first letter of each folder above the last: ~/work/shop is ~/w/shop. If that is
  over 35 characters, its middle is left out. -r shows full paths.

  -a, --all-hosts
      Also ask the other machines, over SSH: those in the config file
      (~/.config/agls/config.toml), Herdr and Rex. The MACHINE column says where each agent is;
      "local" is this machine. A machine that fails is a warning on stderr; the exit status is
      non-zero only if none answered. "always_all_hosts = true" under [general] in the
      config file makes -a the default for every command that has it, except with -c; -a=false
      then asks only this machine.

  -H, --host HOST
      Ask only the machine HOST, over SSH, even with "always_all_hosts" on. HOST is a name from
      the MACHINE column; any other is used as an SSH destination, such as an alias or
      USER@HOST. "local" is this machine. Not with -a.
        agls agents -H buildbox

  -c, --current
      Keep only the agents working in the current directory itself, not in its subdirectories.
      Looks only on this machine, even with "always_all_hosts" on. Not with -a or -H. With -f,
      both must match.

  -l, --all-columns
      Add the PID, UPTIME, MEM (resident memory) and MODEL columns to the table. No effect on
      --json, which always has everything.

  -r, --raw
      Show full paths and, with -l, UPTIME in seconds. No effect on --json.

  -j, --json
      Print JSON instead of a table:
      {"generated_at_ms", "hosts": [{"name", "source", "ok", "error"}],
       "sessions": [...]}

  -f, --filter-jq EXPR
      Keep only the agents for which this jq expression is true. It runs on each agent's JSON,
      so use the field names below, not the column headings. select(...) works too. It filters
      only; it doesn't reshape the output. Unknown values are absent, so give string functions
      a default:
        agls agents -f '.status == "busy"'
        agls agents -a -f '.host != "local"'
        agls agents -f '(.model // "") | startswith("claude-")'
      Fields: host, agent_cli, pid, ppid, tty, command, cpu_percent, mem_mb, started_at_ms,
      elapsed_secs, cwd, project_name, git_branch, session_id, session_match, background, name,
      status, model, version, config_root, transcript_path, children.

  -t, --timeout DURATION
      With -a or -H, the longest to wait for each machine, such as 5s or 1m. Default 20s. A
      machine that can't be connected to within 5s is given up on sooner.

agls sessions

  Lists every transcript on this machine, running or ended, sorted by machine (this one first)
  and project, most recently active first in each, unless -s says otherwise. "#" is the row's
  number, and PROJECT the working directory, shortened as in "agls agents". Sub-agent
  transcripts are left out. With -a or -H, other machines need an agls that has this command.

  -c, --current
      Keep only the live sessions, which a running agent has open, in the current directory
      itself, not in its subdirectories. Looks only on this machine, as for agents, so not
      with -a or -H. A Codex session that can't be matched to its terminal is left out.

  -s, --sort project|last_active|session_id
      How to sort each machine's sessions: by project (the default), with the most recently
      active first in each; by last_active, most recent first whatever the project; or by
      session_id. This machine always comes first, then the others in alphabetical order.
      --json is in the same order.
        agls sessions -s last_active

  -r, --raw
      Show full paths, LAST ACTIVE as seconds ago and SIZE in bytes. No effect on --json.

  -a, -H, -j, -f, -t work as for agents. The fields are: host, agent_cli, session_id, cwd,
  project_name, modified_at_ms, size_bytes, transcript_path, live. "live" is whether a running
  agent has it open, and absent if that isn't known; the machine's "live_error" under "hosts"
  then says why.
    agls sessions -f '.project_name == "agls"'

  To export, loop over the list (this needs jq installed). A failed copy exits non-zero, so
  remove what it left:
    agls sessions -a -j | jq -r '.sessions[] | [.host, .session_id] | @tsv' |
      while IFS="$(printf '\t')" read -r host id; do
        out="$host-$id.jsonl"
        agls trace -r -H "$host" "$id" </dev/null > "$out" || rm -f "$out"
      done

agls trace [SESSION-ID|INDEX]

  Prints a session's transcript, running or ended, as text with colors: the user's prompts and
  the agent's replies, as "-k ` + trace.TracesFilter + `" does. -k and -o format it differently,
  and -r prints the file itself. Take the ID from "agls sessions". Without one, it picks the
  agent running in the current directory. Looks only on this machine, unless given -a or -H.

  If several agents are running in the current directory, it lists them instead. INDEX is an
  agent's "#" in that list, not in that of "agls agents" or "agls sessions". It can change when
  an agent starts or ends, so scripts should use the session ID. Not with -a or -H.
    agls trace 2

  -a, --all-hosts
      If the session isn't on this machine, look for it on the others. Needs a session ID. Asks
      every machine, so -H is quicker if you know which. "always_all_hosts" applies only with a
      session ID and without -H.

  -H, --host HOST
      The machine the session is on, as in the MACHINE column. Default "local". Needs a session
      ID. -k and -o still run here, so the other machine needs only "trace".

  -r, --raw
      Print the file exactly as it is, JSON lines, such as to save a copy. It holds the whole
      conversation, including tool output. Not with -k or -o. An agls before -r always does
      this, so for one that asks this machine over SSH, it's the default.
        agls trace -r SESSION-ID > copy.jsonl

  -k, --jq-output-filter-key KEY[,ADDON...]
      Format the transcript with a ready-made filter, which prints JSON lines, then any addons,
      from left to right. Addons pick turns or make it readable text. In first_N and last_N, N
      is a number from 1 to 100. Default: ` + trace.TracesFilter + `. Giving -k replaces all of
      it but the base filter, so add fmt_shell to keep the colored text. "agls jq" lists the
      keys and their aliases:
        agls trace -k user SESSION-ID
        agls trace -k full_agents,last_10,fmt_shell SESSION-ID
        agls trace -k full,l10,fshell SESSION-ID   (the same, with aliases)
        agls trace -k l10,fshell SESSION-ID        (the same: full_agents is the default base)

  -o, --trace-output-jq EXPR
      Format the transcript with your own jq expression. It runs once, on the list of all the
      file's JSON lines (like "jq -s"). Strings it outputs are printed as text, other values as
      JSON. To start from a ready-made filter, save it with "agls jq -o KEY", change it, then:
        agls trace -o "$(cat my-filter.jq)" SESSION-ID
      Keep the double quotes, or the shell splits the script into words. Not with -k.

agls live

  Prints one JSON document with what each running agent on this machine has been doing, idle
  ones included. By default, shows the user's prompts and the agent's replies in the last 10
  turns, as "-k ` + trace.LiveFilter + `" does:
    {"generated_at_ms", "hosts": [{"name", "source", "ok", "error"}],
     "sessions": [{"host", "agent_cli", "session_id", "session_match", "background", "name",
                   "status", "model", "pid", "elapsed_secs", "cwd",
                   "project_name", "git_branch", "transcript_path", "error",
                   "trace": [...]}]}

  "trace" lists what the filter outputs, so -k and -o reformat it; the document around it stays
  JSON. An agent whose transcript can't be read is still listed, with an "error"; the exit
  status is non-zero if that is all of them. The document holds conversations, so review it
  before sharing.

  -a, -H, -f, -t work as for agents, and -k, -o as for trace:
    agls live -f '.status == "busy"'
    agls live -f '.session_id == "SESSION-ID"'
    agls live -a -k short_agents,last_20
  If no agent matches -f, "sessions" is empty and the exit status is still 0.
  Without a base filter, -k keeps the default one, full_agents. With one, it shows every turn
  unless you add a limit:
    agls live -k last_20         (full_agents,last_20)
    agls live -k user            (every turn)
    agls live -k user,last_20
  With -a or -H, each remote transcript is copied here whole and then filtered, so the other
  machines need only "trace".

agls summary

  Lists what each running agent on this machine needs from you, with the links to answer it.
  For the conversations themselves, use "agls live".

  With "enable_ai = true" under [summary] in the config file, a model sorts them into groups,
  each agent on one line:
    QUICK            waiting for something that takes a few minutes
    LONG             waiting for something that needs a sitting, such as labelling
    NOT SUMMARIZED   unknown: the model left it out, or its conversation can't be read
    WAITING ON A JOB needs nothing from you, and will go on by itself
    WORKING          at work, with what it's doing
    NO MESSAGES YET  just started; named only, unless given -v
    NOTHING NEEDED   named only, unless given -v
    BACKGROUND       every background session, whatever it needs; named only, unless given -v
  A waiting agent's line starts with a word for what it needs first: Decision, Approve, Label,
  Review, Answer, Login, Secret, Manual, Run or Spend, or another if the model finds none fits.
  Then it says what, and how many more there are. With -s, what a question or action link asks
  for starts with such a word too. In each group, agents on machines where no
  agent is working come first, then those last active longest ago. The first line names those
  machines, of those that answered.

  A job is a background command, monitor, cron job, wakeup or background agent that Claude
  Code started, and that its transcript doesn't show as ended. Those from before the agent's
  process started (except durable cron jobs), monitors past their time limit and one-time jobs
  past their time are left out. A command or monitor of an agent with no child process "may be
  dead". A machine with a job that may still run isn't named as having nothing working; with
  -f, only the agents shown count. Jobs that Claude Code didn't start, such as in the system's
  crontab, and Codex's aren't seen, nor those on a machine whose agls is older.

  Each job has a line with its kind, its schedule or when it started, and what it does: the
  description that Claude Code recorded, or for a cron job or wakeup, the model's few words on
  its prompt, so only with "enable_ai". A job's command is never read.

  Below a line are the links in the agent's conversation, in full: every gad question or action
  ("blocker") and plan URL in the replies to the last prompt that has any, and every pull
  request URL there, or else those of the latest message with one. They are matched in the
  text, not written by the model. A link keeps its scheme, host, port and path, and no query;
  only a blocker link keeps its fragment. Any host matches and nothing is checked, so look at
  where a link goes before following it. One that has since been dealt with still shows.
  It runs "claude", once for every few agents, with the haiku model and no tools, and uses its
  login and quota. This sends the first turn and the last 3 of each conversation, Codex's too
  and with long messages cut, the prompts of pending cron jobs and wakeups, and blocker and
  plan URLs, to Anthropic.
  They can hold secrets.

  Summaries are saved in summaries.json in agls's cache folder (~/.cache/agls, or on macOS
  ~/Library/Caches/agls), which only you can read, and used again until the conversation
  changes. Each run deletes those not used for a day. Delete the file to have all written anew.

  Without the setting, which is the default, nothing is sent. It then says how to turn it on,
  and lists each agent with its state, project, machine, branch, links and a quote from the
  conversation instead, as it also does if claude fails for all of them:
    Asked   the user's last prompt
    Said    the last line of the agent's reply to it

  -v, --verbose
      With summaries, also print each agent's branch and CLI, what a waiting one is doing and
      all it needs, and list those that need nothing in full.

  -s, --short-urls
      On a terminal, print each link as a short label that opens it: the repository and number
      of a pull request, or the plan's name, with the question's number or the end of its ID.
      With "enable_ai", a question, action or plan link is followed by the model's few words on
      what it asks or is for. It uses OSC 8 hyperlinks, which iTerm2, kitty, WezTerm, Ghostty,
      Windows Terminal and GNOME Terminal support, among others. A terminal without them shows
      only the label.
      "summary_short_url = true" under [general] in the config file makes -s the default, and
      -s=false prints full URLs for one run. Update agls before adding it: an older one ignores
      the whole file.
      Piped output and --json keep the full URLs.

  -j, --json
      Print JSON instead, ordered waiting first and at work last. Unknown values are absent:
      {"generated_at_ms", "hosts": [{"name", "source", "ok", "error"}],
       "sessions": [{"agent": {"host", "agent_cli", "model", "status", "pid", "elapsed_secs",
                               "cwd", "project_name", "git_branch", "background"},
                     "session": {"session_id", "session_match", "name", "transcript_path",
                                 "size_bytes", "modified_at_ms"},
                     "state", "doing", "needs", "asks": [{"kind", "ask"}], "effort",
                     "links": [{"kind", "url", "about", "ask_kind"}],
                     "jobs": [{"kind", "since_ms", "schedule", "next_ms",
                               "about", "doubtful"}],
                     "asked", "said", "error"}]}
      "state" is waiting, working, idle, shell or unknown. "doing" and "needs" are there only
      if a model wrote them, with "needs" empty if the agent needs nothing; otherwise "asked"
      and "said" are. "effort" is quick or long, and "kind" of a link blocker, plan or pr.
        agls summary -j | jq -r '.sessions[] | select(.state == "waiting") | .needs'

  -a, -H, -f, -t work as for agents. -f sees an agent as "agls agents --json" shows it, not as
  the JSON above:
    agls summary -a
    agls summary -f '.status != "busy"'

agls tui

  Browses what "agls summary" lists, full screen: the agents on the left, grouped by what they
  need from you, and on the right the selected one's asks and last reply, its whole
  conversation, and its links. It needs a terminal, and only reads: it can't answer an agent.
  Colors are off if $NO_COLOR is set.

  The sections are numbered from 1 in the order listed: QUICK, LONG, NOT SUMMARIZED, WAITING
  ON A JOB, WORKING, NO MESSAGES YET, NOTHING NEEDED and BACKGROUND. The last two start
  collapsed, and BACKGROUND is every background session, whatever it needs. One with no agents
  isn't listed and takes no number.

  It opens at once and fills in as the machines answer, their conversations are read and the
  model summarizes them. Until then, tool calls can't be shown. An agent that the model is
  still summarizing has a spinner beside it. On a refresh all do, until it's known which ones
  need a new summary.

  It gets the agents as "agls summary" does, so with "enable_ai = true" it sends excerpts to
  Anthropic in the same way, at the start and on each refresh, automatic ones included.
  Without it, there are no asks, only the conversations.

  Keys that move act on the side that is lit: the list, or the right side.

  up, down, j, k   in the list, move through sections and agents; on the right side,
                   scroll 5 lines
  d, u             half a screen; also pgdn and pgup, and ctrl+d and ctrl+u
  t, b             top and bottom; also home and G
  left, right      Summary, Transcript, Links; also h and l
  enter, tab       light the other side; enter on a section collapses or opens it
  esc              clear a search, and else go back to the list
  [, ]             on the right side of a transcript, your previous and next prompt
  c                in a transcript, show or hide tool calls
  f                the right side full screen, and back
  1 to 9           go to a section, or the last; again, to collapse or open it
  g                group by machine, or by what the agents need
  /, n, N          search the right side; the next and previous match
  ?                list the hotkeys
  r                get the agents again
  a                get them again every so often: off (the default), or 1 to 60 minutes
  q, ctrl+c        quit

  A transcript opens at its end. A tool call is its tool's name and the file, pattern or
  description it was given, never a command or its output, as those can hold secrets. For
  another machine's agent, c copies its whole transcript here over SSH and leaves those out
  here. Codex's are only their names. Under 80 columns, only the list or the right side is
  shown at a time.

  -a, -H, -f, -t work as for summary.
    agls tui -a

agls jq

  Lists the ready-made filters for -k in trace and live, with a key and a description for
  each. Base filters pick what to show: the user's prompts, the conversation, a shortened
  conversation, or every line. Addons follow one, to keep only some turns or to format the
  result. Give at most one of these flags:

  -o, --output-as-jq KEY[,ADDON...]
      Print only the jq script, with any addons joined to it, such as to change it for
      "trace -o". As with -k, the default base filter is full_agents.

  -d, --describe KEY
      Print that filter's full description and script.

  -v, --verbose
      Print every filter's full description and script.

agls init
  Creates the config file, ~/.config/agls/config.toml (or under $XDG_CONFIG_HOME), from an
  example with a comment on each setting. It asks whether you have remote machines, and whether
  Claude may write summaries ("enable_ai"). For remote machines, it prints a prompt for an AI
  agent to add them. Enter means no. Without a terminal it asks nothing and uses the defaults.
  If the file already exists, it changes nothing and exits non-zero.

agls config KEY VALUE
  Changes one setting in the config file, and creates the file first, with the defaults, if
  there is none. The rest of the file, comments included, stays as it is. KEY is a setting in
  the file, such as enable_ai or always_all_hosts, with or without its section
  (summary.enable_ai). Machines ([[hosts]]) can only be added by editing the file. It writes
  nothing if agls couldn't use the result, such as with a value that isn't allowed.
    agls config enable_ai true
    agls config default_command tui

agls doctor
  Checks the config file, and lists everything wrong with it. An error makes agls ignore the
  whole file: broken TOML (only the first is found), an unknown or misplaced setting, or a
  value agls can't use. A warning is something extra, which the rest of the file works without:
  a setting that no longer does anything, a machine listed twice, or a leftover config.json.
  It changes nothing and contacts no machine. It exits non-zero if there is an error.

agls version
  Prints this version and whether its update channel has a newer one.
  A config setting this agls doesn't know, such as a newer one's, is only a warning here.

  --list [CHANNEL]
      List each channel's builds instead, newest first, and the repository they come from; or
      only CHANNEL's: release, rc or dev.

agls update
  Installs the newest build of this machine's update channel over this agls, if it is newer.
  The channel is "channel" under [update] in the config file: "release" (the default), "rc"
  (also alpha, beta and rc builds) or "dev" (also dev builds). The rc and dev builds can come
  from another repository, such as a private one, named by "rc_repo" or "dev_repo" there; it's
  read with $GH_TOKEN, $GITHUB_TOKEN or gh's login.
  A config setting this agls doesn't know, such as a newer one's, is only a warning here.

  --version V
      Install that build instead: an older one, or a prerelease such as v0.3.0-rc.1, which
      comes from its channel's repository.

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

// noArgs parses a command that takes nothing but --help.
func noArgs(name, help string, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls "+name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintf(stderr, "Usage: agls %s\n\n%s\n", name, help) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%s takes no arguments", name)
	}
	return nil
}
