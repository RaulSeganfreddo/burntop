# burntop

btop for your AI usage and spend: a terminal dashboard that shows how much is left on your AI subscriptions and how much your pay-as-you-go APIs are costing.

> **Early development.** burntop reads NanoGPT, DeepSeek, Mistral and the limits of Claude Code, saves the values and shows them in a dashboard.

## What it reads

- Claude Code: subscription limits, read from the official status line data
- NanoGPT: balance, spend per API key, subscription quota
- DeepSeek: balance, with spend estimated from its changes
- Mistral: Vibe quota

Data stays on your machine, in a local SQLite database.

## Try it

You need Go 1.26 or later. Linux is the first target.

```sh
go build -o burntop .
./burntop doctor
./burntop collect
./burntop status
./burntop
```

- `doctor` checks that every source answers.
- `burntop` without a command opens the dashboard.
- `collect` reads balance, spend and quotas once and saves them. You can run it from a timer: it prints no values, and exits with an error if something could not be read.
- `status` shows the saved values with their age, without using the network. `status --json` gives them to other programs: amounts are in millionths of the currency, times in UTC, and what is not known is `null`. New fields can appear; `version` changes only if a field is removed or changes meaning.

Without a configuration file, burntop reads the keys from `NANOGPT_API_KEY`, `DEEPSEEK_API_KEY` and `MISTRAL_API_KEY`, and skips the providers whose key is not set. `doctor` reports the HTTP status, field names and types, never keys or values. No request uses a model.

## Dashboard

One entry for each provider, with a row for each quota of its subscription and one for its pay as you go spend and balance. Subscriptions come first, then providers with both, then pay as you go only. Under the list are the limits over time and the spend of each day. The values here are made up:

```
 burntop                                     [today]  7 days  30 days     12:00
╭─┐providers┌──────────────────────────────────────────────────────────────────╮
│ ▌ Claude Code Pro       5h     ■■■■■■■■■■■■■■■■■■■■□□□□□□□  74%  1h 20m  now │
│                         7d     ■■■■■■■■■■□□□□□□□□□□□□□□□□□  38%  3d 4h   now │
│                                                                              │
│   Mistral     EDU       month  ■■■□□□□□□□□□□□□□□□□□□□□□□□□  12%  9d       2m │
│                                                                              │
│   NanoGPT     Sub+PAYG  week   ■■■■■■■■■■■□□□□□□□□□□□□□□□□  41%  3d       2m │
│                         spend  ▁▁▂▅█▂▇    $0.4200 today     $7.10 left    2m │
│                                                                              │
│   DeepSeek    PAYG      spend  ▁▁█▃▁▇█   ~$0.0800 today     $3.55 left    2m │
╰──────────────────────────────────────────────────────────────────────────────╯
╭─┐Claude Code 5h┌───┐74%┌─╮╭─┐Claude Code 7d┌─┐38%┌─╮╭─┐Mistral month┌──┐12%┌─╮
│      ⢀                   ││                        ││                        │
│     ⢀⣾                 ⢠ ││                        ││                        │
│    ⢀⣾⣿                ⢠⣿ ││                        ││                        │
│   ⢀⣾⣿⣿        ⣴      ⢀⣸⣿ ││                   ⣀⣀⣀⣀ ││                        │
│  ⢀⣾⣿⣿⣿      ⣠⣾⣿     ⢀⣿⣿⣿ ││ ⣤⣤⣤⣤⣤⣤⣶⣶⣶⣶⣶⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿ ││                        │
│  ⣾⣿⣿⣿⣿     ⣴⣿⣿⣿     ⣾⣿⣿⣿ ││ ⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿ ││ ⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶⣶ │
│ 24h ago              now ││ 24h ago            now ││ 24h ago            now │
╰──────────────────────────╯╰────────────────────────╯╰────────────────────────╯
╭─┐spend per day (UTC)┌───────────────────────────────────────┐~$0.5000 today┌─╮
│                                                                              │
│ $0.6000                                     ~$0.5100          ~$0.5000       │
│                                              ⣶⣶⣶⣶⣶⣶⣶           ⣶⣶⣶⣶⣶⣶⣶       │
│                                    ~$0.3300  ⣿⣿⣿⣿⣿⣿⣿           ⣿⣿⣿⣿⣿⣿⣿       │
│                                     ⣤⣤⣤⣤⣤⣤⣤  ⣿⣿⣿⣿⣿⣿⣿           ⣿⣿⣿⣿⣿⣿⣿       │
│ $0.3000                   ~$0.1800  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿ ~$0.1900  ⣿⣿⣿⣿⣿⣿⣿       │
│                            ⣤⣤⣤⣤⣤⣤⣤  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣤⣤⣤⣤⣤⣤⣤  ⣿⣿⣿⣿⣿⣿⣿       │
│         ~$0.0600 ~$0.0700  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿       │
│   $0.00  ⣶⣶⣶⣶⣶⣶⣶  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿  ⣿⣿⣿⣿⣿⣿⣿       │
│           Fri 4    Sat 5    Sun 6    Mon 7    Tue 8    Wed 9    today        │
╰──────────────────────────────────────────────────────────────────────────────╯
 ↑↓ select   ⏎ details   tab period   t theme   r refresh   ? help   q quit
```

From 120 columns, the models are beside the spend. This is their box, cut out of a wide screen:

```
╭─┐models┌──────────────────────────────────────────────────────────────┐NanoGPT, 30 days┌─╮
│ model          key                                             requests  tokens    spend │
│ atlas-ultra    work  ■■■■■■■■■■■■■■■□□□□□□□□□□□□□□□□□□□□□□□□□        42  610.0K    $3.05 │
│ atlas-deep     work  ■■■■■■■■■■□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□       180    2.3M    $2.15 │
│ atlas-one      home  ■■■■■■■□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□       640    5.8M    $1.40 │
│ atlas-halberd  work  ■■■■□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□        95  900.0K  $0.8000 │
│ atlas-maria    work  ■■■□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□       130    1.2M  $0.6000 │
│ atlas-flash    home  ■□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□□     4,800   12.5M  $0.2500 │
╰──────────────────────────────────────────────────────────────────────────────────────────╯
```

On the screen, the empty part of a bar is dim, the graphs have a bright edge over a faded body, and in the spend each provider has its own colour, named in a legend.

- **Limits.** One box for each quota, with its use from 0 to 100% over the last 24 hours, 7 days or 30 days. Where nothing was read the graph is blank. After a read, at least that much was used until the window is reset: the graph stays there, without its bright edge, up to the next read or the reset. With too many quotas for the width, those of the selected provider are always shown.
- **Spend.** One column for each of the last 7 days, or 30. They are UTC days, so the numbers of today can differ from those of a website that uses your time zone. The days outside the period are faded. `·` is a day without spend and `?` a day that is not known, or only in part. A day is blank if it is from before burntop knew the spend: a line under the chart says whose spend is not counted in all the days.
- **Models.** What each model and key spent in the period, with requests and tokens, for the selected provider or else the first that reports it. Today that is NanoGPT.
- From 140 columns, the details of the selected provider are beside the list. If they do not fit, `enter` opens them on a page of their own.
- The small chart of a row covers 30 days if there is room for them, else 7.

| Key | |
| --- | --- |
| `↑` `↓`, `j` `k` | select a provider, or scroll |
| `enter` | details of the provider |
| `esc` | back |
| `tab`, `1` `2` `3` | today, 7 days or 30 days; for the limits, 24 hours, 7 days or 30 days |
| `t` `T` | next or previous theme |
| `b` | background of the theme on or off |
| `r` | read everything again |
| `?` | help, with the meaning of the marks |
| `q`, `ctrl+c` | quit |

It reads the providers again when it opens and every 5 minutes. On its own it never runs Claude Code, leaves alone a provider that was tried less than 5 minutes ago, and for an hour one that answered "access denied" or "too many requests". `r` does what `collect` does. What the status line of Claude Code saves appears within a few seconds.

It uses the whole window and adapts to its size: a narrow or low one loses the models first, then the limits, the spend and the bars, and keeps the numbers.

### Themes

The colours come from well known themes: [Ayu](https://github.com/ayu-theme/ayu-colors) (the default), [Catppuccin](https://github.com/catppuccin/catppuccin), [Dracula](https://github.com/dracula/dracula-theme), [Gruvbox](https://github.com/morhetz/gruvbox), [Monokai](https://monokai.pro), [Nord](https://github.com/nordtheme/nord) and [Tokyo Night](https://github.com/tokyo-night/tokyo-night-vscode-theme). Thanks to their authors. A theme paints its background over the whole window, and its faint text is lightened where needed to stay readable.

`terminal` uses only the 16 colours of your terminal, so it follows its theme. A terminal with only 16 colours gets it in any case, and `NO_COLOR` turns colours off: the empty part of a bar then has hollow squares.

`t`, `T` and `b` change the look until you quit. To keep it, set it in the configuration file:

```toml
[dashboard]
theme = "ayu"     # ayu, catppuccin, dracula, gruvbox, monokai, nord, tokyo-night or terminal
background = true # false leaves the background of your terminal
```

burntop never writes that file.

## Configuration

burntop reads `~/.config/burntop/config.toml`, or `$XDG_CONFIG_HOME/burntop/config.toml` if that variable is set. Only the providers listed there are used; a file with nothing but `[dashboard]` keeps them all, as without a file. The file says where to find each key and never contains the key itself:

```toml
[providers.deepseek]
key_command = ["secret-tool", "lookup", "service", "burntop", "key", "deepseek"]

[providers.mistral]
key_env = "MISTRAL_API_KEY"

# NanoGPT reports spend per key, so you can list several keys of one account.
[[providers.nanogpt.keys]]
label = "coding"
key_command = ["pass", "show", "nanogpt/coding"]

[[providers.nanogpt.keys]]
label = "chat"
key_command = ["pass", "show", "nanogpt/chat"]
```

- `key_command` is a program that prints only the key, such as the command of your password manager. It is written as a list of arguments and runs without a shell, so `~`, `$VARIABLES` and pipes do not work. It has 30 seconds to answer.
- `key_env` is the name of an environment variable, in capital letters.
- `label` is a name of your choice, up to 24 characters. Every key in a list needs one.
- A provider listed without a key uses its default variable, the one named above.
- `enabled = false` turns a provider off without deleting its settings.

The file can start programs, so burntop refuses it if it belongs to a user other than you or root, or if others have permission to write to it. After creating it, run `chmod 600` on it.

With a configuration file, `doctor` and `collect` exit with an error if they cannot get one of the keys, but they still try the others.

To store a key in the system keyring (KWallet or GNOME Keyring), run this and paste the key when asked:

```sh
secret-tool store --label="burntop: DeepSeek" service burntop key deepseek
```

While the dashboard is open, a `key_command` cannot ask for anything in the terminal: use a password manager that asks in a window of its own, or unlock it first.

Prefer `key_command` to variables exported for your whole session: every program you start could read them, and some, such as Mistral's Vibe CLI, would use them instead of their own key.

## Claude Code

Claude Code sends the usage of its subscription limits to the command of its [status line](https://code.claude.com/docs/en/statusline). burntop can listen there:

```sh
go build -o ~/.local/bin/burntop .
~/.local/bin/burntop setup claude
```

`setup claude` shows the change to `~/.claude/settings.json`, asks before making it and keeps a private copy of the old file next to the database. If you already have a status line, it keeps working as before: burntop runs it with the same input. Put the program where it will stay, because Claude Code will run it from there. If you move it, run `setup claude` again.

If you have a configuration file, turn Claude Code on there too:

```toml
[providers.claude]
plan = "Pro" # only shown, any text you like
```

From the JSON that Claude Code sends, burntop saves only the two limits, the session identifier and the time spent waiting for answers, which tells new data from old.

With Claude Code turned on in the configuration file, `collect` and `r` in the dashboard also ask Claude Code itself, so that the limits can be updated while you are not using it:

```sh
claude -p "/usage" --safe-mode --no-session-persistence --output-format json --model haiku --max-turns 1 --tools ""
```

- It runs at most every 5 minutes, only if no limit was saved in that time, and never inside Claude Code or the terminal of its IDE extensions, where the status line does the job. After a failure, or if you quit while it runs, burntop waits an hour.
- It costs nothing today. If Claude Code ever reports a cost for it, or no longer says, burntop does not run it again for 7 days.
- It gets only the environment variables it needs, never one with an API key.
- Of the answer only the two percentages and their reset times are kept. The rest, which describes how you work, is never saved or shown.
- `claude` must be in the `PATH`, which is often short in a timer.
- To turn it off, add `usage_command = false` under `[providers.claude]`.

burntop itself never reads your Claude login. Check the age of the limits: they are only as new as the last time one of these two ways gave them.

## What the numbers mean

- NanoGPT reports the spend of each key, so spend made with keys that are not in the configuration is not counted. Balance and subscription belong to the whole account.
- When you remove a key from the configuration, what it had already spent still counts, until it is more than 30 days old. If you give a key a new label, its history follows it.
- DeepSeek reports only the balance. Its spend is an estimate, marked with `~`: a drop between two reads counts as spend. A top-up between two reads hides the spend in between, and the spend before the first read is unknown.
- Days start at midnight UTC, because NanoGPT counts them that way.
- When a source cannot be read, its last value stays, with its age. `unknown` means that burntop does not know, never zero, and a `+` after an amount means that some of the spend may be missing.

## Privacy

Everything stays in `~/.local/share/burntop/usage.db`, or `$XDG_DATA_HOME/burntop/usage.db` if that variable is set. Only you can read that file. burntop never writes API keys to its output, logs or database. From local logs it will read only identifiers, model names, timestamps and token counts, never messages.

## License

[MIT](LICENSE). burntop is not affiliated with or endorsed by any of the providers it supports.
