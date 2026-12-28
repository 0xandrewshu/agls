# Formatting traces with jq

`agls trace -o EXPR [SESSION-ID|INDEX]` runs a jq expression on a session's
transcript. The input is a list of every JSON line in the file, unchanged, so
these depend on how Claude Code and Codex write transcripts. Those are internal
formats and can change between releases. Each base filter below works on both.

Get a session ID from `agls sessions`; add `-a` to look on other
machines too, or `-H HOST` for one you name.
Without an ID, `agls trace` picks the agent running in the current directory.
Without `-k` or `-o`, it uses `-k full_agents,fmt_shell`.

To use these, give `agls trace -k` one base filter, then any addons, separated by
commas. They apply from left to right, and a `fmt_` addon goes last:

```sh
agls trace -k full_agents SESSION-ID
agls trace -k full_agents,last_10,fmt_shell SESSION-ID
```

Most keys have a short alias, given after the key in the headings below, so this
is the same as the last one:

```sh
agls trace -k full,l10,fshell SESSION-ID
```

The base filter can be left out, which means `full_agents`: `-k l10,fshell` is the
same again. In `agls live`, `-k` with no turn addon either also keeps its limit
of 10 turns, so `-k fshell` there means `full_agents,last_10,fmt_shell`.

`agls jq` lists the keys and aliases. To change a filter or a chain of them, save its jq
script, edit the file and pass its contents to `-o`. Keep the double quotes, or
the shell splits the script into words:

```sh
agls jq -o full_agents,last_10 > my-filter.jq
agls trace -o "$(cat my-filter.jq)" SESSION-ID
```

# Base filters

Each picks what to show from a transcript and outputs JSON lines (JSONL). Except
for `raw`, that is one record per message:

```json
{"turn": 1, "role": "user", "text": "List the files"}
{"turn": 1, "role": "agent", "text": "There are three."}
```

A turn is a user prompt and everything up to the next one. Anything before the
first prompt is turn 0.

## "user" - Only the user's prompts

What the user typed, including prompts queued while the agent was working. Leaves
out images, and slash commands that Claude Code ran itself, such as `/clear`.

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {role: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {role: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then {role: "agent", text: (.message.content | map(select(.type == "text")) | text)}
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {role: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {role: "agent", text: (.payload.item.content | text)}
  else empty end
  | select(.text != "");
def number(records): foreach records as $r (0; if $r.role == "user" then . + 1 else . end; {turn: .} + $r);

number(.[] | said) | select(.role == "user")
```

## "full_agents", "full" - The user's prompts and the agent's full replies

Leaves out tool calls and results, thinking, sub-agents, and text the harness
inserted as if from the user.

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {role: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {role: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then {role: "agent", text: (.message.content | map(select(.type == "text")) | text)}
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {role: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {role: "agent", text: (.payload.item.content | text)}
  else empty end
  | select(.text != "");
def number(records): foreach records as $r (0; if $r.role == "user" then . + 1 else . end; {turn: .} + $r);

number(.[] | said)
```

## "full_jobs", "fjobs" - Like full_agents, with the background jobs started and ended

The records of `full_agents`, each with the time it was written as `at`, and between them one for each background command, monitor, cron
job, wakeup or background agent that Claude Code started or ended: `role` is `job` and `text` is
empty. A `call` record holds the description Claude Code recorded for a job, or a cron job's or
wakeup's prompt, cut short; no command is in any. `agls summary` uses it. Codex gets no such
records.

```json
{"turn": 1, "role": "job", "text": "", "event": "start", "kind": "bg", "id": "abc123", "at": "2026-01-02T03:04:05.000Z"}
```

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {role: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {role: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then {role: "agent", text: (.message.content | map(select(.type == "text")) | text)}
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {role: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {role: "agent", text: (.payload.item.content | text)}
  else empty end
  | select(.text != "");
def number(records): foreach records as $r (0; if $r.role == "user" then . + 1 else . end; {turn: .} + $r);

# What the agent called the job, or had a cron job or wakeup run. Never the command.
def call:
  if .isSidechain or .type != "assistant" then empty
  else .message.content | arrays | .[] | select(.type == "tool_use")
    | select((.name == "Bash" and .input.run_in_background == true)
        or (.name | IN("Monitor", "Agent", "Task", "CronCreate", "ScheduleWakeup")))
    | {event: "call", call: .id, about: ((.input.description // "") | .[:200]),
       prompt: (if .name == "CronCreate" or .name == "ScheduleWakeup" then (.input.prompt // "") | .[:600] else "" end)}
  end;
def job:
  if .isSidechain or (.toolUseResult | type) != "object" then empty
  else .toolUseResult as $r
    | ([.message.content? | arrays | .[] | select(.type == "tool_result") | .tool_use_id][0]) as $call
    | (if $r.backgroundTaskId then {event: "start", kind: "bg", id: $r.backgroundTaskId}
       elif $r.taskId and ($r | has("timeoutMs"))
         then {event: "start", kind: "monitor", id: $r.taskId, timeout_ms: (if $r.persistent then 0 else $r.timeoutMs end)}
       elif $r.humanSchedule then {event: "start", kind: "cron", id: $r.id, schedule: $r.humanSchedule,
         recurring: $r.recurring, durable: $r.durable, next_ms: $r.nextFireAt, max_age_ms: $r.maxAgeMs}
       elif $r.isAsync == true and $r.agentId then {event: "start", kind: "agent", id: $r.agentId}
       elif $r.scheduledFor then {event: "start", kind: "wakeup", id: "wakeup", next_ms: $r.scheduledFor}
       elif $r.task_id and $r.task_type then {event: "end", id: $r.task_id}
       elif ($r | keys) == ["id"] then {event: "end", id: $r.id}
       else empty end)
    | if .event == "start" then . + {call: $call} else . end
  end;
# A notice that has a status says that a task ended. Only the harness's records are read, as a
# tool's output could hold the same words.
def notice:
  (if .type == "queue-operation" then .content
   elif .type == "user" and .origin.kind? == "task-notification" then (.message.content | text)
   elif .type == "attachment" and .attachment.commandMode? == "task-notification" then (.attachment.prompt | text)
   else empty end)
  | select(type == "string" and startswith("<task-notification>") and contains("<status>"))
  | capture("<task-id>(?<id>[A-Za-z0-9_-]+)</task-id>")
  | {event: "end", id: .id};
# The messages say when they were written, which `agls tui` shows.
def message: .timestamp as $at | said | . + (if $at then {at: $at} else {} end);
def record: message, ((call, job, notice) + {role: "job", text: "", at: .timestamp});

number(.[] | record)
```

## "short_agents", "short" - The user's prompts, with the agent's replies shortened

Everything the agent said in a turn is joined into one record, then cut to its
first and last 100 characters.

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {role: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {role: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then {role: "agent", text: (.message.content | map(select(.type == "text")) | text)}
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {role: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {role: "agent", text: (.payload.item.content | text)}
  else empty end
  | select(.text != "");
def number(records): foreach records as $r (0; if $r.role == "user" then . + 1 else . end; {turn: .} + $r);
def short: if length <= 200 then . else "\(.[:100])\n  [...]\n  \(.[-100:])" end;

[number(.[] | said)] | group_by(.turn)[]
| (.[] | select(.role == "user")),
  (map(select(.role == "agent")) | select(. != [])
   | {turn: .[0].turn, role: "agent", text: (map(.text) | join("\n") | short)})
```

## "raw" - Every line of the transcript, with its turn

Everything the agent wrote to the file: tool calls and results, thinking,
sub-agents and the harness's own records. Each line is as it was, plus its
`turn`, so that addons such as `last_N` work. The `fmt_` addons don't, as these
lines have no `role` or `text`. For the file exactly as it is, use
`agls trace -r` instead.

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {role: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {role: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then {role: "agent", text: (.message.content | map(select(.type == "text")) | text)}
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {role: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {role: "agent", text: (.payload.item.content | text)}
  else empty end
  | select(.text != "");

foreach .[] as $line (0; if any($line | said; .role == "user") then . + 1 else . end; $line + {turn: .})
```

# Addons

Each takes the list of a base filter's records. `first_N` and `last_N` output
records again, so others can follow them; `fmt_` addons output text.

## "first_N", "fN" - Only the first N turns, such as first_10

N is a whole number from 1 to 100, which starts the script. Counts only turns the
base filter has a record for.

```jq
10 as $n
| ([.[].turn] | unique | .[:$n]) as $keep | .[] | select(.turn | IN($keep[]))
```

## "last_N", "lN" - Only the last N turns, such as last_10

N is a whole number from 1 to 100, which starts the script. Counts only turns the
base filter has a record for.

```jq
10 as $n
| ([.[].turn] | unique | .[-$n:]) as $keep | .[] | select(.turn | IN($keep[]))
```

## "fmt_text", "ftext" - Plain text, for reading or saving to a file

Each record as `user:` or `agent:` and its text. Control characters in
the conversation become `?`.

```jq
def clean: explode | map(if (. < 32 and . != 9 and . != 10) or (. >= 127 and . < 160) then 63 else . end) | implode;

.[] | "\(.role): \(.text | clean)\n"
```

## "fmt_shell", "fshell" - Text for the terminal, with colors

Like `fmt_text`, with colored labels and the user's prompts on a dark grey
background. The grey is filled in before each line's text, because filling after
it can erase the last character of a line as wide as the terminal.

```jq
def clean: explode | map(if (. < 32 and . != 9 and . != 10) or (. >= 127 and . < 160) then 63 else . end) | implode;
def color(codes): "\u001b[\(codes)m";
def grey: split("\n") | map(color("97;48;5;237") + "\u001b[K" + . + color("0")) | join("\n");

.[]
| if .role == "user" then color("1;32") + "user:" + color("22;97") + " \(.text | clean)" | grey + "\n"
  else color("1;36") + "\(.role):" + color("0") + " \(.text | clean)\n" end
```
