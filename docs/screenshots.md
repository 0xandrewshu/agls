# Screenshots

Every machine, session and message shown here is invented. Back to the [README](../README.md).

## `agls agents`

The agents running on every machine.

![agls agents --all-hosts: six agents on three machines, with their status, session ID, branch and directory](screenshots/agents.png)

## `agls sessions`

Every transcript, running or ended.

![agls sessions --all-hosts: eight sessions, with their project, when they were last active and their size](screenshots/sessions.png)

## `agls trace`

A session's transcript in the terminal.

![agls trace: the user's prompts and the agent's replies about a flaky test](screenshots/trace.png)

## `agls live`

What running agents are doing, as JSON.

![agls live, filtered to busy agents: JSON with the agent's details and the user's last prompt](screenshots/live.png)

## `agls summary`

What each agent needs from you, with links. This needs `enable_ai`; see
[Summaries](reference.md#summaries).

![agls summary: agents grouped into quick, long, waiting on a job, working and nothing needed](screenshots/summary.png)

## `agls tui`

The same, full screen, with each agent's conversation.

![agls tui: the list of agents on the left, and the selected agent's summary on the right](screenshots/tui.png)
