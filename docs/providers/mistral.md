# Mistral

| | |
| --- | --- |
| Shows | your plan and how much of its Vibe allowance is used |
| Needs | an API key made for Vibe |
| Name in the configuration | `mistral` |
| Default variable | `MISTRAL_API_KEY` |

## Good to know

- The key must be able to read the usage of Vibe. One made for Vibe can. A key for the API alone was not tried.
- Vibe reads the same variable, and would use that key instead of its own. Do not export it for your whole session: use a `key_command`, or a `key_env` with another name. See [Configuration](../configuration.md).
- The spend of the API is not read.
- burntop has been tried with one plan only. Others may have different allowances: if something looks wrong, [open an issue](https://github.com/RaulSeganfreddo/burntop/issues).
