# Commands by use case

What to run for the things you're likely to want. `agls help` describes every flag, and the
[reference](reference.md) has the JSON fields and how other machines are reached. Words in capitals,
such as `HOST` and `SESSION-ID`, are yours to fill in.

## `agls agents`: what's running

| To... | Run |
| --- | --- |
| See the agents on this machine | `agls agents` |
| See them on every machine | `agls agents -a` |
| See them on one other machine | `agls agents -H HOST` |
| See only those in this directory | `agls agents -c` |
| See only the busy ones | `agls agents -f '.status == "busy"'` |
| See only those on other machines | `agls agents -a -f '.host != "local"'` |
| Add PID, uptime, memory and model | `agls agents -l` |
| Show full paths | `agls agents -r` |
| Use the list in a script | `agls agents -j` |

## `agls sessions`: find a transcript

| To... | Run |
| --- | --- |
| List every transcript, running or ended | `agls sessions` |
| See the most recently active first | `agls sessions -s last_active` |
| Find those of one project | `agls sessions -f '.project_name == "PROJECT"'` |
| Find the live ones in this directory | `agls sessions -c` |
| Search every machine | `agls sessions -a` |
| See full paths, and plain seconds and bytes | `agls sessions -r` |

## `agls trace`: read a session

| To... | Run |
| --- | --- |
| Read the agent running in this directory | `agls trace` |
| Read any session, running or ended | `agls trace SESSION-ID` |
| Read one on another machine | `agls trace -H HOST SESSION-ID` |
| Read one without knowing which machine has it | `agls trace -a SESSION-ID` |
| Read only its last 10 turns | `agls trace -k last_10,fmt_shell SESSION-ID` |
| See only your prompts | `agls trace -k user,fmt_shell SESSION-ID` |
| Skim it, with the replies shortened | `agls trace -k short_agents,fmt_shell SESSION-ID` |
| Save it as plain text | `agls trace -k fmt_text SESSION-ID > session.txt` |
| Keep a copy of the raw file | `agls trace -r SESSION-ID > session.jsonl` |

`-o EXPR` formats a transcript with your own jq expression; see [Trace filters](trace-recipes.md).

## `agls live`: what running agents are doing

| To... | Run |
| --- | --- |
| Get the last 10 turns of every running agent, as JSON | `agls live` |
| See more turns | `agls live -k last_20` |
| See only your prompts | `agls live -k user,last_20` |
| See only the busy agents | `agls live -f '.status == "busy"'` |
| See one session | `agls live -f '.session_id == "SESSION-ID"'` |
| Cover every machine, with shorter replies | `agls live -a -k short_agents,last_5` |

To have an agent catch you up, ask it to run `agls live -k full_agents,last_5` and summarize the
result. Each entry also has the transcript's path, to read further.

## `agls summary`: what needs you

| To... | Run |
| --- | --- |
| See what each agent needs, with links | `agls summary` |
| Cover every machine | `agls summary -a` |
| Leave out the busy ones | `agls summary -f '.status != "busy"'` |
| See everything each one is doing and needs | `agls summary -v` |
| Show links as short labels you can click | `agls summary -s` |
| Print only what the waiting agents need | `agls summary -j \| jq -r '.sessions[] \| select(.state == "waiting") \| .needs'` |

By default it quotes each conversation. To have a model group agents by what they need, set
`enable_ai = true` under `[summary]` in the config file. That
[sends excerpts to Anthropic](reference.md#summaries). The last command above needs it, and jq.

## `agls tui`: browse full screen

| To... | Run |
| --- | --- |
| Browse the agents and their conversations | `agls tui` |
| Cover every machine | `agls tui -a` |
| Watch one other machine | `agls tui -H HOST` |

Press `?` inside it for the keys.

## Setup and upkeep

| To... | Run |
| --- | --- |
| Create a config file | `agls init` |
| Check the config file for errors and leftovers | `agls doctor` |
| Choose what `agls` runs without arguments | `default_command = "tui"` under `[general]` in the [config file](reference.md#a-default-command) |
| Have Claude write the [summaries](reference.md#summaries) | `agls config enable_ai true` |
| Change another setting | `agls config KEY VALUE` |
| List the ready-made filters for `-k` | `agls jq` |
| See your version, and whether there's a newer one | `agls version` |
| Update agls | `agls update` |
