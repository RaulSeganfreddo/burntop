# Claude Code

| | |
| --- | --- |
| Shows | the 5-hour and 7-day limits of your Claude subscription |
| Needs | Claude Code, and one command to set it up |
| Name in the configuration | `claude` |

burntop never reads your Claude login: the limits come from Claude Code itself.

## Set it up

Claude Code sends the usage of its limits to the command of its [status line](https://code.claude.com/docs/en/statusline). burntop can listen there:

```sh
burntop setup claude
```

This shows the change to the settings of Claude Code and asks before making it. It also keeps a private copy of the old file, and says how to undo.

- The limits appear the next time you use Claude Code.
- If you already have a status line, it keeps working as before.
- Claude Code will run burntop from where it is now. If you move the program, run the command again.

If you have a [configuration file](../configuration.md), turn Claude Code on there too:

```toml
[providers.claude]
plan = "Max" # only shown, any text you like
```

## Updates while you are not using it

The status line speaks only while Claude Code is in use. If Claude Code is turned on in the configuration file, `burntop collect` and `r` in the dashboard also ask it directly, with its own command `claude -p "/usage"`.

- It runs rarely: not if a limit was just saved, not for a while after a failure, and never inside Claude Code.
- It costs nothing today. If Claude Code ever reports a cost for it, or no longer says, burntop stops asking for some days.
- It cannot use tools, its session is not saved, and it never gets a variable with an API key.
- `claude` must be in the `PATH`, which is often short in a timer.

## What is saved

The limits with their reset times, the session identifier, and the time spent waiting for answers, which tells new data from old. The rest of what Claude Code sends, such as how you work, is never saved or shown.

## Settings of its own

| Setting | |
| --- | --- |
| `plan` | the name of your plan, only to show it |
| `usage_command` | `false` keeps only the status line, and never runs `claude` |
