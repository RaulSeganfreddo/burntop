# burntop

**btop for your AI usage.** A terminal dashboard that shows how much is left on your AI subscriptions and how much your pay-as-you-go APIs are costing.

[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
![Go 1.26.12 or later](https://img.shields.io/badge/go-1.26.12%2B-00ADD8?logo=go&logoColor=white)
![Platform: Linux](https://img.shields.io/badge/platform-Linux-555)

![The burntop dashboard: a list of providers with bars for their quotas, graphs of the limits over 7 days, the spend of each day and the cost of each model](docs/images/dashboard.png)

<p align="center"><sub>The values and the models in the pictures are made up.</sub></p>

> [!NOTE]
> burntop is young and in early development, so providers, screens and settings can still change.

## Features

- **All in one place.** Subscription limits, balances and spend of every provider, on one screen that adapts to your window.
- **Limits over time.** See how fast you use each quota and when it resets.
- **Spend by day, key and model**, as far as each provider reports it, for today, 7 days or 30 days.
- **Honest numbers.** Every value has its age, estimates are marked, and what is not known is shown as unknown, never as zero.
- **Private.** Your data stays in a local database. No telemetry, and API keys are never saved.
- **For scripts too.** `burntop status --json` gives the saved values to bars and widgets.
- **Themes you know**, such as Catppuccin, Dracula, Gruvbox and Tokyo Night.

## Providers

| Provider | Limits | Balance | Spend | It needs |
| --- | :---: | :---: | --- | --- |
| [Claude Code](docs/providers/claude-code.md) | ✓ | | | one command to set it up |
| [Mistral](docs/providers/mistral.md) | ✓ | | | an API key |
| [NanoGPT](docs/providers/nanogpt.md) | ✓ | ✓ | by day, key and model | an API key |
| [DeepSeek](docs/providers/deepseek.md) | | ✓ | by day, estimated | an API key |

Use one or all of them. Each has a page with what it reads and how to set it up. This list will change: if a provider is missing, [ask for it](https://github.com/RaulSeganfreddo/burntop/issues).

burntop only reads usage and billing: none of its requests calls a model.

## Install

You need [Go](https://go.dev/dl/) 1.26.12 or later.

```sh
go install github.com/RaulSeganfreddo/burntop@latest
```

This puts `burntop` in `~/go/bin`, or in `$GOBIN` if you set it. If your shell does not find it, add that directory to your `PATH`.

<details>
<summary>Your distribution has an older Go</summary>

If `go version` says 1.21 or later, this downloads the right version to build burntop, and leaves yours as it is:

```sh
GOTOOLCHAIN=auto go install github.com/RaulSeganfreddo/burntop@latest
```

If it is older than that, install Go from [go.dev](https://go.dev/dl/).

</details>

<details>
<summary>Build it from source</summary>

```sh
git clone https://github.com/RaulSeganfreddo/burntop.git
cd burntop
go build -o ~/.local/bin/burntop .
```

</details>

Linux is the supported system, and any distribution should do. burntop also builds for macOS, but nobody has tried it there yet. It does not build for Windows.

## Quick start

**1. Give it a key.** To try burntop, a variable in the current terminal is enough. The [page of each provider](#providers) says which one. In bash or zsh, run this, paste the key and press enter. Nothing appears while you paste, and the key does not stay in the history:

```sh
read -rs DEEPSEEK_API_KEY && export DEEPSEEK_API_KEY
```

One provider is enough to start: those without a key are skipped.

**2. Check that it works.** `doctor` tries every provider that has a key, and never shows keys or values:

```sh
burntop doctor
```

**3. Open the dashboard.**

```sh
burntop
```

A provider that needs no key, such as Claude Code, has a command to set it up instead: see its page. To keep your keys in a password manager, write a [configuration file](#configuration).

## Usage

| Command | |
| --- | --- |
| `burntop` | open the dashboard |
| `burntop collect` | read every provider once and save the values, for example from a timer |
| `burntop status` | print the saved values, without using the network |
| `burntop status --json` | the same, [for other programs](docs/numbers.md#json) |
| `burntop doctor` | try the providers that need a key and explain what fails |
| `burntop setup claude` | set up [Claude Code](docs/providers/claude-code.md) |

In the dashboard:

| Key | |
| --- | --- |
| `↑` `↓` | select a provider |
| `enter` | its details |
| `tab` | today, 7 days or 30 days |
| `r` | read everything again now |
| `t` | next theme |
| `?` | all the keys, and what the marks mean |
| `q` | quit |

While it is open, the dashboard reads the providers again every 5 minutes. More in [the dashboard](docs/dashboard.md).

## Configuration

burntop works without a configuration file. With one, you choose the providers and where each key comes from. The file is `~/.config/burntop/config.toml`, and it never contains a key:

```toml
[providers.deepseek]
key_command = ["secret-tool", "lookup", "service", "burntop", "key", "deepseek"]

[providers.claude]
enabled = true

[dashboard]
theme = "tokyo-night"
```

Once the file lists a provider, only those listed are used. [Configuration](docs/configuration.md) explains every setting and how to store a key in the system keyring.

## Themes

Press `t` to try them. Ayu, in the picture at the top, is the default, and `terminal` uses the colours of your terminal.

![The dashboard in other themes: Catppuccin, Dracula, Gruvbox, Monokai, Nord and Tokyo Night](docs/images/themes.png)

## Privacy

- Everything is saved in `~/.local/share/burntop/usage.db`, which only you can read. burntop talks only to the providers you turn on.
- API keys are never written to the output, the logs or the database.
- burntop uses only the keys you give it. It never reads the logins that other programs save.

## Documentation

- [Providers](#providers): one page for each, with what it reads and how to set it up
- [The dashboard](docs/dashboard.md): the charts, all the keys, window sizes and themes
- [Configuration](docs/configuration.md): every setting, and keys in the system keyring
- [What the numbers mean](docs/numbers.md): estimates, UTC days, unknown values and JSON

## Contributing

Bug reports and ideas are welcome in the [issues](https://github.com/RaulSeganfreddo/burntop/issues). The output of `burntop doctor` helps: it has no keys or amounts, but check the key labels and the variable names before you post it.

Before sending code, run `gofmt -l .`, `go vet ./...` and `go test ./...`. The tests never use the network, and their data must be made up.

## License

[MIT](LICENSE). burntop is not affiliated with or endorsed by any of the providers it supports.

The colours come from [Ayu](https://github.com/ayu-theme/ayu-colors), [Catppuccin](https://github.com/catppuccin/catppuccin), [Dracula](https://github.com/dracula/dracula-theme), [Gruvbox](https://github.com/morhetz/gruvbox), [Monokai](https://monokai.pro), [Nord](https://github.com/nordtheme/nord) and [Tokyo Night](https://github.com/tokyo-night/tokyo-night-vscode-theme). Thanks to their authors.
