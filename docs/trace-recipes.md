# Formatting traces with jq

`agls traces -o EXPR [SESSION-ID]` runs a jq expression on a session's
transcript. The input is a list of every JSON line in the file, unchanged, so
these depend on how Claude Code and Codex write transcripts. Those are internal
formats and can change between releases. Each expression below works on both.

Get a session ID from `agls sessions`; add `-a` to look on other
machines too, or `-H HOST` for one you name.
Without an ID, `agls traces` picks the agent running in the current directory.

To use one of these, give its key to `agls traces -k`:

```sh
agls traces -k user SESSION-ID
```

To change one, save its jq script, edit the file and pass its contents to `-o`.
Keep the double quotes, or the shell splits the script into words:

```sh
agls jq -o user > my-filter.jq
agls traces -o "$(cat my-filter.jq)" SESSION-ID
```

`agls jq` lists the keys.

## "user" - Only the user's prompts

What the user typed, each followed by a `---` line. Includes prompts queued
while the agent was working. Leaves out images, and slash commands that Claude
Code ran itself, such as `/clear`.

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;

.[]
| if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then .message.content
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then .attachment.prompt
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then .payload.item.content
  else empty end
| text | select(. != "") | "\(.)\n---"
```

## "full_agents" - The user's prompts and the agent's full replies

Leaves out tool calls and results, thinking, sub-agents, and text the harness
inserted as if from the user.

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {who: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {who: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then {who: "agent", text: (.message.content | map(select(.type == "text")) | text)}
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {who: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {who: "agent", text: (.payload.item.content | text)}
  else empty end
  | select(.text != "");

.[] | said | "\(.who): \(.text)\n"
```

## "short_agents" - The user's prompts, with the agent's replies shortened

Everything the agent said between two user messages is joined, then cut to its
first and last 100 characters.

```jq
def text: if type == "string" then . else [.[]? | .text? // empty] | join("\n") end;
def said:
  if .isSidechain or .isMeta then empty
  elif .type == "user" and .origin.kind? == "human" then {who: "user", text: (.message.content | text)}
  elif .type == "attachment" and .attachment.type? == "queued_command" and .attachment.origin.kind? == "human"
    then {who: "user", text: (.attachment.prompt | text)}
  elif .type == "assistant" then {who: "agent", text: (.message.content | map(select(.type == "text")) | text)}
  elif .type == "event_msg" and .payload.item.type? == "UserMessage" then {who: "user", text: (.payload.item.content | text)}
  elif .type == "event_msg" and .payload.item.type? == "AgentMessage" then {who: "agent", text: (.payload.item.content | text)}
  else empty end
  | select(.text != "");
def short: if length <= 200 then . else "\(.[:100])\n  [...]\n  \(.[-100:])" end;

reduce (.[] | said) as $m ([];
  if $m.who == "user" then . + [{user: $m.text, agent: []}]
  elif length == 0 then [{agent: [$m.text]}]
  else .[-1].agent += [$m.text] end)
| .[]
| (if .user then "user: \(.user)" else empty end),
  (if .agent == [] then empty else "agent: \(.agent | join("\n") | short)" end),
  ""
```

## "tool_calls" - Only the agent's tool calls

One line per call: the tool and its input. Results aren't shown.

```jq
.[]
| if .type == "assistant" then
    .message.content[] | select(.type == "tool_use") | "\(.name) \(.input | tojson)"
  elif .type == "response_item" and (.payload.type == "function_call" or .payload.type == "custom_tool_call") then
    .payload | "\(.name) \(.input // .arguments | tojson)"
  else empty end
```
