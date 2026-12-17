# stablecoin-reserve-service

Watches stablecoin mint and burn events, reconciles supply against reserves and alerts on drift

Part of my [learning roadmap](https://github.com/Syriacode/Mini-Blockchain/blob/main/ROADMAP.md).

| | |
|---|---|
| Language | go |
| Claude Code technique practiced | **parallel subagents** (one per component) |

## What it does

Watches every mint and burn of a stablecoin, and reads `totalSupply()` at the same block.
Reads the bank balance from a JSON statement and compares the two: drift = reserves − supply.
Alerts when the status changes, through the log or a webhook.
Serves the latest answer as JSON on `GET /status`, or `503` when it doesn't know.

## How it fits together

```text
 StableCoin on Anvil                          bank.json
         │ mint and burn logs, totalSupply()      │
         ▼                                        ▼
   chain/ Watcher                             bank/ File
         └─────────────▶ service.go Check() ◀─────┘
                               │  recon.Reconcile()   (only math)
                  ┌────────────┴────────────┐
                  ▼                         ▼
           alert/ Alerter              GET /status
           log or webhook
```

## The five statuses

They are checked in this order, and the first match wins.

| Status | Meaning | What a person should do |
|---|---|---|
| `MISMATCH` | mints − burns differs from `totalSupply()` | Fix the service's view first: check `--start-block` and the node, then restart. Trust no other number until then. |
| `STALE` | the bank statement is older than `--max-age` | Fix the bank feed. The reserves are unknown, so don't assume they are fine. |
| `OK` | the drift is within the tolerance ($1.00 by default) | Nothing. |
| `UNDER` | dollars are missing | Act now. Confirm the alert, stop the minter (set its allowance to 0, or `pause()`, which also stops all transfers), then find the deposit or burn the excess. |
| `OVER` | there are extra dollars | Look in the morning: a redemption wire not sent yet, or a customer who paid and got no tokens. |

## Run it

Checks (no node or network needed):

```bash
go test -count=1 ./...
go vet ./...
gofmt -l .
```

### Set up the local demo

This needs Go, Foundry, and the [upgradeable-stablecoin](https://github.com/Syriacode/upgradeable-stablecoin)
repo next to this one (clone it with `--recursive`). The commands are for bash (Git Bash on Windows).

In one window, start a fresh chain:

```bash
anvil
```

In a second window, from this repo, deploy the coin and create day 1 of the story:

```bash
cd ../upgradeable-stablecoin
ADMIN=0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 forge script script/Deploy.s.sol --rpc-url http://127.0.0.1:8545 --broadcast --unlocked --sender 0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266
cd -

source scripts/demo.sh   # sets TOKEN and ADMIN, and defines tx and bank
tx "grantRole(bytes32,address)" $(cast keccak MINTER_ROLE) $ADMIN
tx "setMinterAllowance(address,uint256)" $ADMIN 10000000000
tx "mint(address,uint256)" $ADMIN 1000000000   # 1,000 tokens
bank 100000                                    # $1,000.00 in the bank
```

The token address in `scripts/demo.sh` is only right on a fresh Anvil.

### Check once

```bash
go run . --token $TOKEN --once
```

The exit code is 1 unless the status is `OK`.

### Run all the time

```bash
go run . --token $TOKEN
```

In another window:

```bash
curl -i http://127.0.0.1:8090/status
```

Stop the service with Ctrl+C.

### Flags

| Flag | Default | Meaning |
|---|---|---|
| `--token` | (required) | token contract address |
| `--rpc` | `http://127.0.0.1:8545` | node URL |
| `--start-block` | `0` | first block to read events from |
| `--bank` | `bank.json` | bank statement file |
| `--tolerance-cents` | `100` | drift we accept, in cents |
| `--max-age` | `24h` | an older statement is `STALE` |
| `--webhook` | (empty: log) | URL to POST alerts to |
| `--once` | `false` | check once and exit |
| `--every` | `2s` | time between checks |
| `--addr` | `127.0.0.1:8090` | address of the status API |

## Design decisions

- **Two counts of the supply, at the same block.** The watcher asks for the head block once, reads events up to it and
  calls `totalSupply()` at it. A new block arriving in between can't cause a false `MISMATCH`. If the service starts
  too late and misses a mint, the two counts disagree even when the bank happens to match the supply.
- **`Reconcile()` is a pure function.** No network, files or clock: the statement's age is passed in. Every status can
  be tested with paper numbers.
- **Cents become token units in one place,** `recon.CentsToUnits`. Amounts are `*big.Int`, never floats, and
  `/status` sends them as strings.
- **Alert on change, and retry a failed send.** The alerter remembers a status only after `Notify` succeeds.
- **`503` when unknown.** `/status` answers `{"status":"UNKNOWN"}` before the first check and after a failed one,
  instead of showing an old `OK`.
- **Interfaces are the seams.** The node, the bank, the alerter and the notifier sit behind small interfaces, so tests
  use fakes.

## Known limitations

- Local chain only, with no protection against reorgs. A real service should read finalized blocks.
- The cursor lives in memory, so a restart reads everything again from `--start-block`.
- The bank statement is a file we trust. An `as_of` in the future never goes stale.
- An `UNDER` that gets worse doesn't alert again.
- Nobody watches the watcher. If a check fails (node or bank file), there is a log line and a `503`, but no alert is
  sent to the webhook.
- This is not an audit. It shows that a number in a statement matches the chain, not that the bank is solvent or the
  statement is honest.

## How I used Claude Code

### What I delegated

### What I reviewed

### A bug I caught

### Something I changed by hand

### What I'd do differently
