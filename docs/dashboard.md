# The dashboard

`burntop` without a command opens it. It has one entry for each provider, with a row for each quota of its subscription and one for its pay-as-you-go spend and balance. An entry shows only what applies to that provider. Subscriptions come first, then providers with both, then pay as you go only.

![The burntop dashboard with made-up values](images/dashboard.png)

## The boxes

**Providers.** Each quota has a bar with how much is used, the time left before it resets and the age of the value. The spend has a small chart of the last days.

**Limits.** One box for each quota, with its use from 0 to 100% over the last 24 hours, 7 days or 30 days. Where nothing was read the graph is blank. After a read, at least that much was used until the window is reset: the graph stays there, without its bright edge, up to the next read or the reset. If there is no room for all, those of the selected provider are always shown.

**Spend per day.** One column for each day, with a colour for each provider.

- They are [UTC days](numbers.md#days).
- The days outside the period are faded.
- `·` is a day without spend and `?` a day that is not known, or only in part.
- A day is blank if it is from before burntop knew the spend. A line under the chart says whose spend is not counted in all the days.

**Models.** What each model and key spent in the period, with requests and tokens. It is about the selected provider, or else the first that reports it. Without one, the box is not there.

**Details.** The selected provider in full. If there is no room beside the list, `enter` opens them on a page of their own. With a single provider and enough room, they take the place of the list.

## Keys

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

## When it reads the providers

It reads them when it opens and every 5 minutes. It leaves alone a provider that was just tried. If one says that it gets too many requests, burntop waits an hour before asking it anything. If it denies access to one thing, such as the spend of one key, only that waits an hour.

`r` reads everything now, as `burntop collect` does. Only these two also ask the providers that are not read on a timer, such as Claude Code: their pages say how.

burntop knows only what it has read. To fill the graphs also while the dashboard is closed, run `burntop collect` from a timer.

## Window size

It uses the whole window. A wide one has the details beside the list and the models beside the spend. A narrow or low one loses the models first, then the limits, the spend and the bars, and keeps the numbers.

## Themes

`ayu` (the default), `catppuccin`, `dracula`, `gruvbox`, `monokai`, `nord`, `tokyo-night` and `terminal`.

![Some of the themes](images/themes.png)

A theme paints its background over the whole window, and its faint text is lightened where needed to stay readable. `terminal` uses only the 16 colours of your terminal, so it follows its theme. A terminal with only 16 colours gets it in any case.

If the variable `NO_COLOR` is set there are no colours, and the empty part of a bar has hollow squares.

`t`, `T` and `b` change the look until you quit. To keep it, set it in the [configuration file](configuration.md#dashboard).
