# NanoGPT

| | |
| --- | --- |
| Shows | the quotas of the subscription, the balance, and the spend by day, key and model |
| Needs | one or more API keys |
| Name in the configuration | `nanogpt` |
| Default variable | `NANOGPT_API_KEY` |

## Several keys

NanoGPT reports what each key spent, so you can list several keys of one account, each with a label:

```toml
[[providers.nanogpt.keys]]
label = "coding"
key_command = ["pass", "show", "nanogpt/coding"]

[[providers.nanogpt.keys]]
label = "chat"
key_command = ["pass", "show", "nanogpt/chat"]
```

## Good to know

- Spend made with keys that are not in the configuration is not counted. Balance and subscription belong to the whole account.
- If you give a key a new label, its history follows it.
- When you remove a key from the configuration, what it had already spent still counts, until it is more than 30 days old.
