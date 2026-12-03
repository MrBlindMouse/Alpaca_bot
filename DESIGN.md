# Alpaca_bot — design document (v2)

Greenfield spec for the Alpaca equal-dollar rebalancer. Operational hard limits: [AGENTS.md](AGENTS.md).

---

## Vision

Personal, always-on **equal-dollar rebalancer** on [Alpaca](https://alpaca.markets) (paper or live):

1. Universe from a **user-owned ticker file** (ordered list), not a scraped index.
2. **How many names are active** grows with account equity each loop—small accounts hold fewer lines; deposits unlock the next symbols in the file.
3. Same **margin + hysteresis** rebalance logic as v1 for symbols in the **active** set.
4. Headless daemon plus a **proper terminal UI** (not Textual).

**Out of scope for v2:** historical backtest, bar cache, strategy comparison, SlickCharts scrape, cap-weight benchmarks.

---

## Chosen stack: **Go + [Bubble Tea](https://github.com/charmbracelet/bubbletea)**

| Why | Detail |
|-----|--------|
| TUI quality | Bubble Tea / Lip Gloss / Bubbles—keyboard-first, works over SSH/tmux. |
| Deployment | One static binary + `.env`; no venv on the server. |
| Fit | Long-lived loop, Alpaca HTTP, JSON state. |

**Layout:** single module, e.g. `cmd/alpaca-bot` with subcommands `run` (daemon) and `tui` (Bubble Tea). Split later only if IPC is needed.

**Libs (initial):** std `net/http`, Charm stack for TUI, `godotenv` or hand-rolled `.env`, structured `slog` logging.

---

## Goals

| Goal | Detail |
|------|--------|
| Equal-$ active lines | One target notional per **active** symbol (see sizing below). |
| Scale with deposits | Recompute **active count** every loop from tradable equity. |
| Low turnover | Margin + peak-tracking + proportional retrace (\|peak\|×margin, dead-band reset). |
| Operability | CLI + TUI, JSONL trade log, optional webhook, circuit breaker. |
| Safety | Sell holdings outside the active set, slippage quarantine, write-off, dry-run. |

---

## Non-goals

- Backtest, bar databases, multi-margin comparison runs.
- Scraped index membership (NASDAQ-100, etc.).
- Multi-user SaaS, non-Alpaca brokers, options/shorts.
- Sub-minute HFT-style loops (keep ~60s tick in RTH/extended).

---

## Universe (file-based)

```mermaid
flowchart LR
  FILE[tickers.txt / tickers.json]
  VAL[Alpaca asset check]
  FILE -->|ordered list| VAL
  VAL --> POOL[eligible pool preserves file order]
  POOL --> ACTIVE[first N_active symbols]
```

### File format

**Simple (default):** `data/tickers.txt` — one symbol per line, `#` comments, order = priority (first = first funded when equity allows).

**Optional JSON:** `{ "symbols": ["AAPL", "MSFT", ...] }` or `{ "symbols": [{ "symbol": "AAPL" }] }`.

Config: `TICKERS_FILE=./data/tickers.txt`.

### Validation

On load and periodically (e.g. daily or RTH open): filter each symbol through Alpaca (tradable, fractionable, US equity). **Drop** invalid symbols with a log line; do not reorder the rest.

### Active vs pool

| Set | Definition |
|-----|------------|
| **Pool** | All eligible symbols from file, in file order. |
| **Active** | `pool[0 : N_active]` where `N_active` is computed each loop (below). |

Only **active** symbols get targets, initial buys, and hysteresis rebalances.

**Inactive** symbols: not in the divisor; after a shrink, dropped names are **liquidated** (not held idle).

---

## Dynamic active ticker count

Each loop, after reading **tradable equity** \(E\):

### Config

| Var | Meaning |
|-----|---------|
| `MARGIN` | \(m\) — hysteresis fraction (e.g. `0.10` = 10%). |
| `ALPACA_MIN_NOTIONAL` | Alpaca minimum order notional in USD (constant **`1`**, config override if Alpaca rules change). |
| `SLICE_SAFETY_BUFFER` | Multiplier \(\beta \geq 1\) on derived min slice (default **`1.1`**—~10% headroom so margin-sized trades stay above the broker floor). |
| `SHRINK_POLICY` | **`liquidate`** (fixed for v2). |

### Minimum slice (derived, not hand-tuned)

Rebalances fire when drift is on the order of \(m\) relative to target \(T\). A typical correction notional is \(\approx m \cdot T\). For that trade to clear Alpaca’s **$1** notional floor:

\[
T_\text{min} = \frac{\text{ALPACA\_MIN\_NOTIONAL}}{m} \cdot \beta
\]

Example: \(m = 0.10\), \(\text{ALPACA\_MIN\_NOTIONAL} = 1\), \(\beta = 1.1\) → \(T_\text{min} = \$11\).  
(Intuition: at 10% margin, a ~10% swing on a **$10** line is ~**$1**; buffer pushes target slightly higher.)

Use \(T_\text{min}\) everywhere below as **MIN_SLICE_USD** (computed each loop from current `MARGIN`, not a separate dollar knob).

### Target per active line (same formula as v1, with \(N = N_\text{active}\))

\[
\text{base\_balance}(N) = \frac{E}{N + \frac{N \cdot m}{2}} = \frac{E}{N \cdot (1 + m/2)}
\]

### Maximum active count from equity alone

\[
N_\text{max}(E) = \left\lfloor \frac{E}{T_\text{min} \cdot (1 + m/2)} \right\rfloor
\]

### Chosen active count

\[
N_\text{active} = \min\bigl(|\text{pool}|,\ \max(0,\ N_\text{max}(E))\bigr)
\]

**Active set** = first \(N_\text{active}\) symbols in the pool.

### Growth behavior (what you asked for)

When \(E\) rises, \(N_\text{max}\) rises → next symbols in the file enter the active set → bot runs **`rebalance_initial`** for new zero-qty lines at the new `base_balance`. No manual “add ticker” step.

### Shrink behavior (`liquidate`)

When \(E\) falls so computed \(N_\text{new} < N_\text{prev}\):

1. **New active set** = `pool[0 : N_new]` (unchanged rule).
2. **Dropped symbols** = `pool[N_new : N_prev]` — lowest-priority names that were active and no longer fit.
3. **Liquidate** each dropped symbol with a full market close **in file order**: `pool[N_new]`, then `pool[N_new+1]`, … (ascending index). Do not liquidate higher-priority (earlier file) names while lower-priority later file names remain open unless already flat.
4. After drops, run normal rebalance on the active prefix only.

Any other holding is liquidated the same way: a name further down the file, or a position that is not in the file at all. Slippage quarantine is the exception for a name that is still active.

Log intent `shrink_liquidate` on each forced exit. **RTH only** (`session == open`)—if shrink is detected during extended/closed, set `pending_shrink` and execute liquidations on the next RTH tick before the regular rebalance pass (ordinary extended-hour rules apply to non-shrink sells only).

**Note:** Tax and turnover are explicit trade-offs; this keeps sizing honest and frees cash for the surviving active slice targets.

### Worked example

- \(E = \$25{,}000\), \(m = 0.10\), \(\beta = 1.1\), Alpaca min = \$1  
- \(T_\text{min} = 1 / 0.10 \times 1.1 = \$11\)  
- Denom per slot: \(11 \times (1 + 0.05) = \$11.55\)  
- \(N_\text{max} = \lfloor 25000 / 11.55 \rfloor = 2164\) — in practice capped by `len(pool)` (e.g. 50 symbols → **50 active**).  
- At \(E = \$200\): \(N_\text{max} = \lfloor 200 / 11.55 \rfloor = 17\) → if pool has 50 names, liquidate `pool[17:50]` in file order until flat, then rebalance 17 lines.

Log each tick (INFO): `active=17/50 t_min=$11.00 target_slice=$... equity=$200`.

---

## Portfolio math (unchanged aside from \(N\))

### Tradable equity

\[
E = \max\bigl(0,\ \text{broker\_equity} - \sum \text{slippage-quarantine MV} - \sum \text{MV not in the ticker file}\bigr)
\]

### Drift, hysteresis, intents

`rebalance_initial`, `rebalance_buy` / `rebalance_sell`, gates `below_margin`, `tracking_peak_diff`, `retrace`, `rebalance_force` (RTH). **Retrace:** while \|diff\| ≥ margin, trade when \|peak\| − \|diff\| ≥ \|peak\|×margin; inside the band peak resets with no trade (so a small peak that only retraces into the band never fires). Apply **only to active symbols**.

Prices: live IEX snapshot minute VWAP (or equivalent); fail closed if snapshot missing.

---

## Market sessions & orders (live)

Unchanged from v1:

| Session | Orders |
|---------|--------|
| `open` | Market notional, poll fills |
| `extended` | Limit ±0.5%, maintain/cancel after 300s |
| `closed` / `holiday` | No new rebalance |

---

## Runtime architecture (v2)

```mermaid
flowchart TB
  subgraph entry [Entry]
    CLI[alpaca-bot run]
    TUI[alpaca-bot tui]
  end

  subgraph core [Core]
    LOOP[tick loop]
    CLK[market clock]
    UNI[load file + N_active]
    REB[rebalance engine]
    LIM[limit maintenance]
    BAL[hourly balances]
  end

  subgraph io [I/O]
    ALP[Alpaca REST]
    STATE[state.json]
    LOG[trades.jsonl / orders.jsonl]
  end

  CLI --> LOOP
  TUI --> LOOP
  LOOP --> CLK --> UNI --> REB
  LOOP --> LIM
  LOOP --> BAL
  REB --> ALP
  LOOP --> STATE
  REB --> LOG
```

- Tick: ~60s open/extended; circuit breaker on consecutive API failures.
- TUI: Bubble Tea app—dashboard, positions (active vs inactive), trades, logs, settings; **no** backtest tab.
- Logging: file only while TUI attached (mirror v1 invariant).

---

## State & persistence

### `trading_state.json`

- `tickers[]` for **pool** symbols (or only active+hysteresis—implementation choice); include `active: bool` per row or derive from `N_active` + order.
- `n_active`, `last_equity`, `margin`, quarantine list, limit order handles.
- Hysteresis `difference` only needed for symbols you still rebalance (active).

### History

Append-only `trades.jsonl` (fills) and `orders.jsonl` (non-fills)—same schema idea as v1.

---

## Configuration (`.env` v2 sketch)

| Key | Purpose |
|-----|---------|
| `VERSION` | `PAPER` \| `LIVE` |
| Alpaca keys | As today |
| `MARGIN` | Hysteresis |
| `TICKERS_FILE` | Ordered universe |
| `ALPACA_MIN_NOTIONAL` | Default `1` |
| `SLICE_SAFETY_BUFFER` | Default `1.1` → \(T_\text{min}\) |
| `SHRINK_POLICY` | `liquidate` (only supported mode in v2) |
| `REMOTE_*`, `LOG_*`, `CIRCUIT_*`, `SLIPPAGE_*` | As v1 |

Remove all `BACKTEST_*` keys in v2.

---

## TUI (v2)

Bubble Tea (or ratatui) screens:

1. **Dashboard** — equity, cash, `N_active`, next symbol waiting in file, circuit state, last tick.
2. **Positions** — active vs inactive; force-balance (RTH); write-off.
3. **Trades / Analytics** — tail JSONL + simple stats.
4. **Logs** — tail file with level filter.
5. **Settings** — margin, paths, reload ticker file, start/stop daemon.

Daemon can expose a Unix socket or localhost HTTP for TUI if you split processes later.

---

## Success criteria (v2)

- [ ] Ticker file load + Alpaca filter; order preserved.
- [ ] `N_active` matches formula for fixture equity values (unit tests).
- [ ] Deposit simulation: equity steps up → new symbol gets initial buy.
- [ ] Shrink policy behaves as configured.
- [ ] Paper: hysteresis buy/sell, extended limit, quarantine, circuit breaker.
- [ ] Single-binary deploy; secrets not in repo.

---

## Open decisions

None.

## Decided

| Topic | Choice |
|-------|--------|
| Stack | Go + Bubble Tea |
| Min slice | \(T_\text{min} = (\text{ALPACA\_MIN\_NOTIONAL} / m) \cdot \beta\) |
| Shrink | Liquidate names that were active and no longer fit, in **file order**, **RTH only** |
| Ticker file | Re-read every loop |
| State | Full eligible pool, file order, `active` on each row |
| v1 | Out of scope. Do not port it |

---

## Related docs

- [AGENTS.md](AGENTS.md) — ops contract for this bot