# burntop

A btop-style terminal dashboard for AI usage: how much is left on subscriptions and how much pay-as-you-go APIs are costing. Written in Go, Linux first, MIT license.

If `.local/SPEC.md` exists, read it before writing code: it holds the detailed design and the order of work. It is a private, gitignored file. Never commit it, and never quote or mention its contents in code, commits, the README or pull requests. Without it, follow this file and the README.

## Design

- Data flows one way: sources, then one adapter per provider, then a local SQLite store, then the dashboard and commands. The dashboard reads only the store and knows nothing about individual providers.
- Every provider can be turned on or off. A disabled provider is not queried, but its history is kept.
- The dashboard is one list with one entry per provider: a row for each subscription quota and, apart from them, a row for the pay-as-you-go spend and balance. An entry shows only the rows that apply now. Subscriptions come first, then providers with both, then pay as you go only.
- Every value carries its source and age. Estimates and manual entries are marked as such.
- A failing provider never blocks the others: its last value stays, with its age.

## Hard rules

1. **No personal data in the repository.** Never commit keys, configuration, databases, real API responses, logs or transcripts. Test fixtures contain made-up values.
2. **Never read, print or ask for API keys.** The user provides them through the environment or a command set in the configuration. The program never writes them to logs, errors or the database.
3. **Never use Claude Code's OAuth token** (`~/.claude/.credentials.json`) or undocumented Anthropic endpoints. Claude limits come only from the status line or from the official command `claude -p "/usage"`.
4. **From transcripts and logs, extract only** identifiers, model, timestamp and token counts. Never message text.
5. **Missing data is "unknown"**, never 0% and never a full allowance.
6. **Never add together subscription fees, real spend and estimated value.**
7. Ask before changing any file outside the repository, especially `~/.claude/settings.json`.

## Conventions

- Code, comments, commits, README and interface are in English.
- Store amounts as integers in millionths of a currency unit, never as `float`.
- Store times in UTC and show them in the local time zone.
- Tests never touch the network: use `httptest` and made-up fixtures.
- Before calling work done, run `gofmt -l .`, `go vet ./...` and `go test ./...`.
