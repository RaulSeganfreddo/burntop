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

`doctor` reads the keys from `NANOGPT_API_KEY`, `DEEPSEEK_API_KEY` and `MISTRAL_API_KEY`, and skips the providers whose key is not set. It reports the HTTP status, field names and types, never keys or values. Its requests do not use any model.

Avoid exporting the keys for your whole session: every program you start could read them, and some, such as Mistral's Vibe CLI, would use them instead of their own.

## Privacy

burntop never writes API keys to its output, logs or database. From local logs it will read only identifiers, model names, timestamps and token counts, never messages.

## License

[MIT](LICENSE). burntop is not affiliated with or endorsed by any of the providers it supports.
