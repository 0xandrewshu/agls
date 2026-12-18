# Formatting traces with jq

`agls traces -o EXPR [SESSION-ID]` runs a jq expression on a session's
transcript. The input is a list of every JSON line in the file, unchanged, so
these depend on how Claude Code and Codex write transcripts. Those are internal
formats and can change between releases. Each base filter below works on both.

Get a session ID from `agls sessions`; add `-a` to look on other
machines too, or `-H HOST` for one you name.
Without an ID, `agls traces` picks the agent running in the current directory.

To use these, give `agls traces -k` one base filter, then any addons, separated by
commas. They apply from left to right, and a `format_` addon goes last:

```sh
agls traces -k full_agents SESSION-ID
agls traces -k full_agents,last_10,format_shell SESSION-ID
```

`agls jq` lists the keys. To change a filter or a chain of them, save its jq
script, edit the file and pass its contents to `-o`. Keep the double quotes, or
the shell splits the script into words:

```sh
agls jq -o full_agents,last_10 > my-filter.jq
agls traces -o "$(cat my-filter.jq)" SESSION-ID
```

# Base filters

Each picks what to show from a transcript and outputs JSON lines (JSONL), one
record per message or tool call:

```json
{"turn": 1, "role": "user", "text": "List the files"}
{"turn": 1, "role": "tool", "name": "Bash", "input": {"command": "ls"}}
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

## "full_agents" - The user's prompts and the agent's full replies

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

## "short_agents" - The user's prompts, with the agent's replies shortened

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

## "tool_calls" - Only the agent's tool calls

One record per call: the tool and its input. Results aren't shown.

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
def call:
  if .type == "assistant" then
    .message.content[] | select(.type == "tool_use") | {role: "tool", name, input}
  elif .type == "response_item" and (.payload.type == "function_call" or .payload.type == "custom_tool_call") then
    .payload | {role: "tool", name, input: (.input // .arguments)}
  else empty end;

number(.[] | said, call) | select(.role == "tool")
```

# Addons

Each takes the list of a base filter's records. `first_N` and `last_N` output
records again, so others can follow them; `format_` addons output text.

## "first_N" - Only the first N turns, such as first_10

N is a whole number from 1 to 100, which starts the script. Counts only turns the
base filter has a record for.

```jq
10 as $n
| ([.[].turn] | unique | .[:$n]) as $keep | .[] | select(.turn | IN($keep[]))
```

## "last_N" - Only the last N turns, such as last_10

N is a whole number from 1 to 100, which starts the script. Counts only turns the
base filter has a record for.

```jq
10 as $n
| ([.[].turn] | unique | .[-$n:]) as $keep | .[] | select(.turn | IN($keep[]))
```

## "format_text" - Plain text, for reading or saving to a file

Each record as `user:`, `agent:` or `tool:` and its text. Control characters in
the conversation become `?`.

```jq
def clean: explode | map(if (. < 32 and . != 9 and . != 10) or (. >= 127 and . < 160) then 63 else . end) | implode;
def content: if .role == "tool" then "\(.name) \(.input | if type == "string" then . else tojson end)" else .text end | clean;

.[] | "\(.role): \(content)" + (if .role == "tool" then "" else "\n" end)
```

## "format_shell" - Text for the terminal, with colors

Like `format_text`, with colored labels and the user's prompts on a dark grey
background. The grey is filled in before each line's text, because filling after
it can erase the last character of a line as wide as the terminal.

```jq
def clean: explode | map(if (. < 32 and . != 9 and . != 10) or (. >= 127 and . < 160) then 63 else . end) | implode;
def content: if .role == "tool" then "\(.name) \(.input | if type == "string" then . else tojson end)" else .text end | clean;
def color(codes): "\u001b[\(codes)m";
def grey: split("\n") | map(color("97;48;5;237") + "\u001b[K" + . + color("0")) | join("\n");

.[]
| if .role == "user" then color("1;32") + "user:" + color("22;97") + " \(content)" | grey + "\n"
  elif .role == "tool" then color("1;33") + "tool:" + color("0") + " \(content)"
  else color("1;36") + "\(.role):" + color("0") + " \(content)\n" end
```
