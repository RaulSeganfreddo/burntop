# Configuration

burntop reads `~/.config/burntop/config.toml`, or `$XDG_CONFIG_HOME/burntop/config.toml` if that variable is set. It never writes that file.

**Without the file**, it takes the key of each provider from its default variable, and skips the providers whose key is not set.

**With the file**, only the providers listed there are used. A file with nothing but `[dashboard]` keeps them all, as without a file.

The file says where to find each key and never contains the key itself.

## Example

```toml
# A key from the system keyring.
[providers.deepseek]
key_command = ["secret-tool", "lookup", "service", "burntop", "key", "deepseek"]

# A key from a variable.
[providers.mistral]
key_env = "VIBE_KEY"

# Several keys of one account, for a provider that reports the spend of each.
[[providers.nanogpt.keys]]
label = "coding"
key_command = ["pass", "show", "nanogpt/coding"]

[[providers.nanogpt.keys]]
label = "chat"
key_command = ["pass", "show", "nanogpt/chat"]

[dashboard]
theme = "ayu"
background = true
```

After creating it, make it yours alone:

```sh
chmod 600 ~/.config/burntop/config.toml
```

The file can start programs, so burntop refuses it if it belongs to a user other than you or root, or if others have permission to write to it.

## Providers

Each one has a table `[providers.<name>]`. Its name, its default variable and the settings that only it has are in [its page](../README.md#providers).

| Setting | |
| --- | --- |
| `key_command` | a program that prints only the key, such as the command of your password manager |
| `key_env` | the name of an environment variable, in capital letters |
| `enabled` | `false` turns the provider off without deleting its settings; its history is kept |

- `key_command` is written as a list of arguments and runs without a shell, so `~`, `$VARIABLES` and pipes do not work. It has 30 seconds to answer.
- A provider listed without a key uses its default variable.
- Where a provider accepts several keys, `keys` is a list. Each key has one of the two settings above and a `label`, a name of your choice up to 24 characters.

## Dashboard

| Setting under `[dashboard]` | |
| --- | --- |
| `theme` | one of the [themes](dashboard.md#themes) |
| `background` | `false` leaves the background of your terminal |

## Store a key in the system keyring

With KWallet or GNOME Keyring, use `secret-tool`. On Debian, Ubuntu and Mint it is in the package `libsecret-tools`, elsewhere usually in `libsecret`. Run this and paste the key when asked:

```sh
secret-tool store --label="burntop: DeepSeek" service burntop key deepseek
```

The first `key_command` of the example above reads it back. For another provider, change both names.

Prefer `key_command` to variables exported for your whole session: every program you start could read them, and some would use them instead of their own key.

## When a key cannot be read

`burntop doctor` says which key and why. With a configuration file, `doctor` and `collect` exit with an error if they cannot get one of the keys, but they still try the others.

While the dashboard is open, a `key_command` cannot ask for anything in the terminal: use a password manager that asks in a window of its own, or unlock it first.
