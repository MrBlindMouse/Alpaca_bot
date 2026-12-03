# AGENTS.md

Role: personal equal-dollar Alpaca rebalancer. One binary, subcommands `run` and `tui`.

## Invariants

- `TICKERS_FILE` defaults to `data/paper/tickers.txt` or `data/live/tickers.txt` from `VERSION`. Re-read every loop. Line order is funding priority.
- `N_active` and slice targets follow DESIGN.md. Names that were active and no longer fit are sold in file order, and only while the session is `open`.
- A holding outside the active set is sold in file order, and only while the session is `open`. Slippage quarantine still skips a name the bot is keeping.
- `trading_state.json` stores the full eligible pool in file order, with `active` on each row.
- `VERSION=PAPER` uses `PAPER_KEY` / `PAPER_SECRET` and the paper API. `VERSION=LIVE` uses `API_KEY` / `API_SECRET` and the live API.
- Never commit `.env` or the json/jsonl/log files under `data/`.

## Non-goals

No backtest, no scraped index, no other brokers.

## Verify

`go test ./...` and `go build -o alpaca-bot ./cmd/alpaca-bot`
