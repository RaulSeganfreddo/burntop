# burntop

btop for your AI usage and spend: a terminal dashboard that shows how much is left on your AI subscriptions and how much your pay-as-you-go APIs are costing.

> **Early development.** The dashboard does not exist yet. For now there is only `burntop doctor`, which checks that the sources answer.

## Planned for the first version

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
```

Without a configuration file, `doctor` reads the keys from `NANOGPT_API_KEY`, `DEEPSEEK_API_KEY` and `MISTRAL_API_KEY`, and skips the providers whose key is not set. It reports the HTTP status, field names and types, never keys or values. Its requests do not use any model.

## Configuration

burntop reads `~/.config/burntop/config.toml`, or `$XDG_CONFIG_HOME/burntop/config.toml` if that variable is set. Only the providers listed there are used. The file says where to find each key and never contains the key itself:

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

With a configuration file, `doctor` exits with an error if it cannot get one of the keys, but it still tries the others.

To store a key in the system keyring (KWallet or GNOME Keyring), run this and paste the key when asked:

```sh
secret-tool store --label="burntop: DeepSeek" service burntop key deepseek
```

Prefer `key_command` to variables exported for your whole session: every program you start could read them, and some, such as Mistral's Vibe CLI, would use them instead of their own key.

## Privacy

burntop never writes API keys to its output, logs or database. From local logs it will read only identifiers, model names, timestamps and token counts, never messages.

## License

[MIT](LICENSE). burntop is not affiliated with or endorsed by any of the providers it supports.
