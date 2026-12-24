# What the numbers mean

| Mark | |
| --- | --- |
| `~` | an estimate |
| `+` after an amount | some of the spend may be missing |
| `!` | a source could not be read |
| `unknown` | burntop does not know; it never means zero |

When a source cannot be read, its last value stays, with its age. The [charts](dashboard.md#the-boxes) have a few marks of their own.

## Reported and estimated spend

Some providers report what was spent, some also for each key and model. burntop shows what they say, for the keys it knows.

Others report only the balance. There the spend is an estimate: a drop between two reads counts as spend. Credit that the provider gave you is left out if it can be told apart, as using it costs nothing and it can expire. A top-up between two reads hides the spend in between, and the spend before the first read is unknown.

The fees of subscriptions are never added to the spend.

What is special about a provider is in [its page](../README.md#providers).

## Days

Days start at midnight UTC for every provider. If a website uses your time zone, its "today" can differ from that of burntop.

## JSON

`burntop status --json` gives the saved values to other programs, without using the network.

- Amounts are in millionths of the currency: `420000` is $0.42.
- Times are in UTC.
- What is not known is `null`.
- New fields can appear. `version` changes only if a field is removed or changes meaning.

## Where they are saved

In `~/.local/share/burntop/usage.db`, or `$XDG_DATA_HOME/burntop/usage.db` if that variable is set. It is an SQLite database that only you can read. To forget everything, close burntop and delete it.
