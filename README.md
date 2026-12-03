# alpaca-bot

Personal equal-dollar rebalancer for one Alpaca account. A ticker file lists the universe in funding order. Each loop the bot funds as many of those names as tradable equity can support, at one shared target, and sells names that used to be active and no longer fit.

One binary, two commands: `run` (headless) and `tui` (keyboard UI). Sizing and order rules are specified in [DESIGN.md](DESIGN.md). Hard limits are in [AGENTS.md](AGENTS.md).

Out of scope: backtests, scraped indexes, and any broker other than Alpaca.

## Build

Go 1.27, as in `go.mod`. The process needs the `America/New_York` timezone.

```sh
go test ./...
go build -o alpaca-bot ./cmd/alpaca-bot
```

## Configure

```sh
cp .env.example .env
```

| `VERSION` | Keys | API |
|-----------|------|-----|
| `PAPER` | `PAPER_KEY`, `PAPER_SECRET` | paper |
| `LIVE` | `API_KEY`, `API_SECRET` | live |

`LIVE` without `--dry-run` prints a warning on stderr before it submits. `.env` is gitignored. Do not commit it.

Runtime files default under **`./data/paper/`** or **`./data/live/`** from `VERSION` (state, logs, journals, and `tickers.txt`). Override any path in `.env` if you want a shared ticker file. `tickers.txt` is one symbol per line, `#` comments, file order = priority; re-read every loop. `.json` universe files work too.

If you still have files in flat `./data/`, copy or point env vars at them, or move e.g. `data/tickers.txt` → `data/paper/tickers.txt`.

Other knobs live in `.env.example`. The ones that change behavior:

| Variable | Default | Effect |
|----------|---------|--------|
| `MARGIN` | `0.10` | Hysteresis band. Also sets the minimum slice. |
| `ALPACA_MIN_NOTIONAL` | `1` | Broker order floor, in dollars. |
| `SLICE_SAFETY_BUFFER` | `1.1` | Multiplier on the minimum slice. |
| `TICK_SECONDS` | `60` | Pause between loops. |
| `DRY_RUN` | `false` | Journal orders and do not submit them. |
| `CIRCUIT_MAX_FAILURES` | `5` | Open the circuit after this many failed loops. `0` disables it. |
| `SLIPPAGE_MAX_PCT` | `0` | Quarantine a fill worse than this percent. `0` disables it. |
| `WEBHOOK_URL` | empty | POST a small JSON body after an order event. |

`SHRINK_POLICY` accepts only `liquidate`.

## Run

```sh
./alpaca-bot run --dry-run --once   # one loop, nothing submitted
./alpaca-bot run --force            # one loop that trades each active name to its target
./alpaca-bot run                    # loop until SIGINT or SIGTERM
./alpaca-bot tui                    # same loop, plus the keyboard UI
./alpaca-bot tui --dry-run
```

`run` logs to stderr and to `LOG_FILE`. `tui` logs to the file only.

`--force` is a single tick. It buys or sells each active name to the shared target and skips any gap under `ALPACA_MIN_NOTIONAL`. The session must be `open`; otherwise the command exits with an error and submits nothing. Combine with `--dry-run` to journal the orders without sending them.

On the first real run the bot buys the active prefix and sells every other holding. Deleting `data/trading_state.json` clears bookkeeping; the next open session sells whatever is not in the new active set.

## What a loop does

1. Read the ticker file. Drop symbols Alpaca does not list as active, tradable, fractionable US equities. The check is cached for 24 hours. The remaining names keep file order.
2. Tradable equity is account equity minus the market value of slippage-quarantined positions and of holdings that are not in the ticker file.
3. The active set is the first `N_active` names. `N_active` and the per-name target are computed every loop. See [DESIGN.md](DESIGN.md) for the formula.
4. Every holding outside that active set is sold in file order, and only while the session is `open`. That includes names that used to be active, names further down the file, and positions that are not in the file at all. A resting order on that name is cancelled first. Outside that session the sale waits. If a name in the file becomes active again before the sale, the sale is dropped.
5. Active names are rebalanced toward the shared target. Sells are sent before buys. Inside the margin band nothing trades. Outside it, the bot waits until diff retraces by at least \|peak\|×margin while still outside the band; if that point would fall inside the band, peak resets with no trade. Orders must clear the broker minimum. A write-off that flattens a name does not buy it back on that same loop. A slippage quarantine skips further trades in a name the bot is keeping.

Sessions use the Alpaca clock in `America/New_York`:

| Session | When | Orders |
|---------|------|--------|
| `open` | Regular hours | Market. A full exit closes the position. |
| `extended` | 04:00 to the open, and the close to 20:00 | Limit 0.5% through the price, cancelled after 300 seconds. |
| `closed` | Overnight, weekend | No new rebalance. |
| `holiday` | Weekday the clock marks closed | No new rebalance. |

Prices come from the IEX snapshot: minute VWAP, then minute close, then the latest trade. A missing price skips that symbol.

Pause (TUI settings, `p`) still reads the account and skips submits. Dry-run writes the journal and does not submit. Pending shrink sales stay pending in both cases.

The circuit opens after `CIRCUIT_MAX_FAILURES` failed loops. The next loop that reads the account successfully clears it and still skips orders. The loop after that trades again. A failed ticker-file read does not count. `c` on the settings screen clears it immediately, so the same loop may trade.

## TUI

Every screen shares the same chrome. The footer always shows what works on that page.

| Key | Meaning |
|-----|---------|
| `←` `→` | Previous / next screen (on **calc**, move the selected input instead—use `1`–`6` to change screen) |
| `1`–`6` | Jump to dashboard, positions, trades, logs, settings, calc |
| `q` | Quit |
| `↑` `↓` or `j` `k` | Move row (positions), scroll (trades, logs), or input field (calc) |
| `+` `−` | Coarse increase / decrease on settings (margin 1%), calc (selected field), or logs (stricter / looser level filter) |
| `,` `.` | Fine decrease / increase on settings (margin 0.1%) and calc (e.g. investment $1) |
| `[` `]` | Page up / down on trades and logs |
| `f` `w` | Positions: force-balance or write off the selected row (RTH) |
| `p` `0` `c` | Settings: pause, clear margin override, reset circuit |
| `r` | Calc: copy live book back into the what-if |

| Screen | Content |
|--------|---------|
| Dashboard | Equity, session, active count, next name in the file, circuit |
| Positions | All symbols with tags; keyboard actions above |
| Trades | Fill journal |
| Logs | Parsed log tail with level filter |
| Settings | Margin, pause, paths, circuit |
| Calc | What-if sizing; nothing here is sent to Alpaca |

## Files

| Path | Contents |
|------|----------|
| `data/paper/` or `data/live/` | Default tree for the current `VERSION`. |
| `.../tickers.txt` | Ordered universe. Safe to edit while the bot is running. |
| `.../trading_state.json` | Pool, active flags, quarantine, open limits. |
| `.../trades.jsonl` | Fills. |
| `.../orders.jsonl` | Order events, including dry-run. |
| `.../balances.jsonl` | Hourly equity snapshot. |
| `.../bot.log` | Log. |

The JSON, JSONL, and log files under `data/` are gitignored.
