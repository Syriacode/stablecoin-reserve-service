# Phase 4 — Stablecoin reserve service in Go (step-by-step guide)

> Read the **Project overview** first, on its own, before you open a terminal. It teaches today's ideas with numbers
> you can work out on paper, and it has a **Go crash course** (section 3) that assumes you know Python and Solidity
> well and Go hardly at all. It repeats what the payments ledger guide taught, on purpose. The steps start at Step 0.
>
> **Two days.** **Part A** (day 1, Steps 0–2, about 2.5 hours): your own stablecoin running on a local chain, the
> function you type by hand (`Reconcile()`), and three components built by **three subagents in parallel**.
> **Part B** (day 2, Steps 3–5, about 2.5 hours): connect the parts and run them against the real contract, turn the
> program into a service that watches all the time, rehearse five incidents, then README and interview questions.
> On day 2, re-read this overview and answer **Check your understanding** at the end **before** you start Part B.
>
> Size cap: 6 steps, one function you type by hand, one big idea (**reconciliation**). The guide is longer than 700
> lines because you asked for all the Go to be explained.

---

## Project overview

### 1. What this project is and why it matters

A stablecoin is a promise: **for every token on the chain, there's one dollar in a bank account.** The tokens and the
dollars live in two systems that don't know about each other. The contract can't see the bank, and the bank can't
see the contract. Somebody has to compare them, all the time, and shout when they disagree. Today you build that
somebody: a small Go service that

1. **watches** every mint and burn of your stablecoin,
2. **reconciles** the token supply with the bank balance, and
3. **alerts** when they drift apart.

**It has really happened.** On October 15, 2025, Paxos minted **300 trillion** PYUSD (PayPal's stablecoin) by mistake
and burned it 22 minutes later ([American Banker](https://www.americanbanker.com/news/paxos-mints-burns-300-trillion-in-paypal-stablecoin-error)).
The intended amount was apparently 300 million: a factor of 10⁶, and the token has **6 decimals**
([Wharton](https://finance-pillar.wharton.upenn.edu/wharton-crypto-insights/three-trillion-pyusd-minted/)). A units
mistake. Section 2c is about exactly that.

**It's also the law.** The US GENIUS Act requires issuers to hold reserves of at least 1 to 1 and to publish the number
of tokens and the make-up of the reserves every month ([12 U.S.C. § 5903](https://www.law.cornell.edu/uscode/text/12/5903)).
Stablecoin and fintech teams (Circle, Coinbase, Paxos, Ripple) need people who can build this. "How would you know if
your supply isn't backed?" is a fair interview question, and after today you'll have an answer with code behind it.

**What you built before that helps (plain recap):**
- **Upgradeable stablecoin:** the token itself: 6 decimals, behind a **proxy**, with a `MINTER_ROLE` and a minter
  **allowance**. `mint()` and `burn()` change the supply. Today it runs on your PC and your service watches it.
- **Chain reader CLI (Week 1 Wed):** your first Go. It used **go-ethereum** to read a block and a balance, `*big.Int`
  for large numbers, and an **interface** so tests could use a fake node. Today uses all three again.
- **Payments ledger (Nov 29):** integer cents, errors, table-driven tests, `net/http`. The ledger is about money moving
  *inside* one system; today is about two systems agreeing.

### 2. The ideas you need today (work these on paper)

#### 2a. The story, in four days

The issuer starts with nothing. Follow the two columns:

```text
 day   what happened                                   supply (chain)   reserves (bank)   drift = reserves − supply
 1     customer wires $1,000; issuer mints 1,000            1,000            1,000              0     OK
 2     customer returns 200 tokens; issuer burns them         800            1,000           +200     OVER
 3     the bank wires the customer their $200                 800              800              0     OK
 4     someone mints 500 with no dollars behind them        1,300              800           −500     UNDER
```

**Drift** is the one number that matters. Read its sign:
- **Negative (UNDER):** dollars are missing. If everyone wants their money back, someone gets nothing. Wake people up.
- **Positive (OVER):** extra dollars. Nobody loses money, but something is unfinished (day 2: the wire hasn't gone out)
  or a customer paid and never got tokens. Look at it in the morning.

You'll type the function that makes this decision, test it with these numbers, and then make this exact story happen on
a chain.

#### 2b. Mint and burn are just transfers with a zero address

An ERC-20 contract emits an event for each balance change: `Transfer(from, to, value)`. There is no separate "Mint"
event in the standard. A **mint** is a transfer **from address zero**, a **burn** is a transfer **to address zero**:

```text
 mint 1,000 to alice      Transfer(from = 0x000…000,  to = alice,      value = 1,000,000,000)    supply goes up
 alice pays bob 250       Transfer(from = alice,      to = bob,        value =   250,000,000)    supply stays the same
 alice's 200 are burned   Transfer(from = alice,      to = 0x000…000,  value =   200,000,000)    supply goes down
```

On the chain an event is stored as a **log** with two parts:

```text
 topics[0]  0xddf252ad…   keccak256("Transfer(address,address,uint256)"): which event this is
 topics[1]  from          (padded with zeros to 32 bytes)      ← you can SEARCH by topics
 topics[2]  to
 data       value         (32 bytes)                           ← you can't search by data
```

To find logs, you ask the node with **`eth_getLogs`**: a contract address, a block range and a topic pattern.
"Mints" is the pattern `[Transfer, zero]`. "Burns" is `[Transfer, anything, zero]`. The positions are combined with
**and**, so "from is zero **or** to is zero" can't be one question: the service asks twice. That's still much cheaper
than downloading every payment ever made.

#### 2c. Units: cents on one side, millionths on the other

The bank counts **cents** (2 decimals). The token counts **units** (6 decimals). One cent is 10,000 units:

```text
 $1,000.00  =  100,000 cents  =  1,000,000,000 units           (100,000 × 10,000)
```

If you compare 100,000 with 1,000,000,000 directly, a perfectly healthy coin looks 99.99% unbacked. If you get
the factor wrong when minting, you print a million times too much, like Paxos. So the rule for this project: **convert once, in one function
(`CentsToUnits`), at the border; inside, everything is token units.** Never floats.

#### 2d. Count the supply in two ways

The contract has `totalSupply()`, so why also add up the events? Because two independent counts check each other:

```text
 from events:   minted − burned  = 1,000 − 200 = 800
 from state:    totalSupply()                  = 800      ✓ we saw everything
```

If your service missed a block (it crashed, the node returned an incomplete answer, you started too late), the two
numbers differ. Say you started watching after the 1,000 mint and saw only the burn: events say 0 − 200 = **−200**, the
contract says 800. That's a **MISMATCH**: not necessarily a problem with the coin, but a problem with *your view* of it,
so no other conclusion can be trusted until it's fixed.

Both numbers must be read **at the same block**. If you add up events until block 10 and then ask for "the latest"
`totalSupply()`, and block 11 arrived in between with a mint, you'd report a mismatch that never existed. So the watcher
asks "which block are we at?" **once** and uses that number for everything.

#### 2e. Old data looks healthy

The bank sends a statement with a date, `as_of`. Imagine the bank connection broke on day 3: the file still says $800
and will say $800 forever. Nothing looks wrong. So a statement older than a limit (24 hours by default) isn't "OK", it's
**STALE**: "I don't know". A monitor that says OK when it doesn't know is worse than no monitor. You'll see this idea
(**fail closed**) three times today: STALE here, a missing JSON field in `bank`, and a `503` in the status API.

#### 2f. The five answers, and their order

We allow a small **tolerance** ($1.00 by default), so rounding or a bank fee doesn't page someone. `Reconcile()` checks
in this order, and the first match wins:

| # | Question | If yes | Why here |
|---|---|---|---|
| 1 | Do events and `totalSupply()` disagree? | `MISMATCH` | we can't trust our supply number |
| 2 | Is the bank statement older than the limit? | `STALE` | we can't trust the bank number |
| 3 | Is the drift within the tolerance, either way? | `OK` | both numbers are good, and they agree |
| 4 | Is the drift negative? | `UNDER` | dollars are missing |
| 5 | Otherwise | `OVER` | extra dollars |

On paper, with a $1.00 tolerance: supply $1,000.00 and reserves $999.00 → drift −$1.00 → **OK** (exactly at the limit).
Reserves $998.99 → drift −$1.01 → **UNDER**. Your tests check both, because `<` and `<=` are the easiest bug to write.

#### 2g. Alert on change, not on every check

The service checks every 2 seconds. If it alerted on each bad check, a 10-minute problem would send 300 messages, and
people would mute the channel. So it alerts only when the **status changes**, and says when it recovers:

```text
 checks:   OK   OK   UNDER   UNDER   UNDER   STALE   OK         alerts:  ALERT UNDER, ALERT STALE, RECOVERED OK   (3, not 7)
```

One trap: if **sending** fails (the chat service is down), the alerter must *not* remember the new status. Otherwise it
thinks it told you, and stays quiet. It only remembers after a successful send, so the next check tries again.

#### 2h. What this does not prove

"Proof of reserves" is a big name. Your service proves that a *number in a bank statement* matches the chain. It doesn't
prove the bank is solvent, that the money isn't also promised to someone else, or that the statement is honest. Real
issuers add a monthly examination by an accounting firm. Say this in interviews before they do.

### 3. Go crash course (compared with Python and Solidity)

Read it once now. The steps point back here as **(G7)** and so on, so you don't need to memorize anything.

#### The basics (you met these in the ledger; here they are again)

| # | Go | What it means | What you know |
|---|---|---|---|
| G1 | `go.mod`, `go.sum` | the project name and its dependencies; `go.sum` holds their checksums | `pyproject.toml` + lock file |
| G2 | `package recon` | **one folder = one package**. Files in the same folder share everything without importing | a Python package |
| G3 | `Reconcile` vs `sum` | **Capital first letter = usable from other packages**; lowercase = private to the package. Enforced | `_name`; Solidity `public`/`private` |
| G4 | `x := 5` / `var s Status` | `:=` declares a variable and guesses its type. `var` declares it with its **zero value** (G5) | `x = 5` |
| G5 | zero values | a variable is never "undefined": numbers start at `0`, strings `""`, bools `false`, pointers/slices/errors `nil` | Solidity works the same way! |
| G6 | `type Limits struct { ToleranceCents int64 }` | named, typed fields. `lim.ToleranceCents` reads one | `@dataclass`; Solidity `struct` |
| G7 | `type Status string` + `const ( StatusOK Status = "OK" … )` | a **named type** with a list of constants. This is how Go does enums | `class Status(str, Enum)` |
| G8 | `func F(a int) (Report, error)` | parameters are "name type"; a function can return several values | `def f(a: int) -> tuple[Report, Error]` |
| G9 | `if err != nil { return err }` | **no exceptions**. A function that can fail returns an `error` last, and you check it right there | `try/except`, but visible on every call |
| G10 | `fmt.Errorf("read mints: %w", err)` and `errors.Is(err, ErrX)` | `%w` **wraps** an error: adds words, keeps the original inside. `errors.Is` finds it again | `raise X from err` + `except X` |
| G11 | `[]Log`, `map[string]string{…}`, `for _, l := range logs` | a slice (list), a map (dict), a loop; `_` throws away the index | `list`, `dict`, `for l in logs` |
| G12 | `func (w *Watcher) Sync(…)` | a **method**: `w` is `self`, declared in front of the name | `def sync(self, …)` |
| G13 | `func TestX(t *testing.T)` in `x_test.go` | a test. `t.Errorf` = report and continue, `t.Fatal` = stop this test, `t.Run` = one subtest | `pytest` + `parametrize` |

#### G14. `*` and `&`: pointers

In Python, passing an object passes a reference: the function can change your object. **Go copies.** Pass a struct to a
function and the function gets its own copy; changes are lost. If you want to share the original, you pass its address:

```go
w := Watcher{next: 5}     // a Watcher
p := &w                   // & = "the address of": p is a *Watcher (pointer to a Watcher)
p.next = 6                // changes w itself: w.next is now 6
```

`*Watcher` in a type means "pointer to a Watcher". `Sync` has a `*Watcher` receiver (G12) because it must **update** the
running totals. `Reconcile` takes a plain `Snapshot` because it only reads. A pointer can be `nil` (pointing nowhere),
and using a `nil` pointer crashes the program (a "panic"): Go's `'NoneType' object has no attribute`.

#### G15. `*big.Int`: numbers as large as Solidity's

Go's `int64` stops at about 9.2 × 10¹⁸. A Solidity `uint256` can be far larger, so go-ethereum uses `*big.Int` from the
standard library. It has **no `+`, `-` or `==`**; you call methods, and the pattern looks odd at first:

```go
c := new(big.Int).Sub(a, b)      // c = a - b.  new(big.Int) makes an empty one; Sub FILLS it and returns it
a.Sub(a, b)                      // a = a - b.  this CHANGES a!
```

So `x.Sub(a, b)` means "put a − b into x", not "x minus something". Rule for today: start with `new(big.Int)` unless you
really mean to change a running total. To compare:

| You want | You write | Why |
|---|---|---|
| `a == b` | `a.Cmp(b) == 0` | `Cmp` returns −1, 0 or +1 for less, equal, greater |
| `a != b` | `a.Cmp(b) != 0` | `a != b` compiles, but compares the two **addresses**: almost always true, a silent bug |
| `abs(a) <= abs(b)` | `a.CmpAbs(b) <= 0` | same, ignoring the signs |
| `a < 0` | `a.Sign() < 0` | `Sign` returns −1, 0 or +1 |

#### G16. `switch` with no value

```go
switch {
case score > 90:        // checked from top to bottom; the first true case runs, then the switch is over
	grade = "A"
case score > 80:
	grade = "B"
default:
	grade = "C"
}
```

It's `if / elif / else`, easier to read. There's no `break`: Go never falls into the next case by itself.

#### G17. Interfaces: "anything that has these methods"

```go
type Notifier interface {
	Notify(ctx context.Context, text string) error
}
```

Any type with a method `Notify` of exactly this shape **is** a `Notifier`. Nobody writes `implements`. It's Python's duck
typing, but checked by the compiler. In this project interfaces are the seams between components: the alerter needs *some*
`Notifier`: the log, a webhook, or a fake in a test that just writes messages into a slice.

#### G18. `time.Duration` and `time.Time`

`24 * time.Hour` is a `Duration`, a length of time. `time.Now()` is a `Time`, a moment. `now.Sub(asOf)` is moment − moment
= duration. Like Python's `timedelta` and `datetime`.

#### G19. `context.Context`: "stop when I say so"

The first parameter of almost every function that waits for something is `ctx`. It carries a deadline or a cancel signal
down through all calls. `context.WithTimeout(ctx, 10*time.Second)` makes one that expires; then a hanging node can't hang
your service. It returns a `cancel` function too, which you call when you're done, to clean up.

#### G20. `defer`: do this at the end

`defer file.Close()` runs when the function returns, however it returns. It's Python's `finally` or `with`, written right
next to the line that opened the thing.

#### The new part: doing two things at once (Step 4)

**G21. Goroutines.** `go service.Run(ctx)` starts `Run` **in the background** and continues immediately. One word, `go`.
Goroutines are so cheap that programs run thousands. Compare `threading.Thread(target=run).start()`. When `main` returns,
all goroutines die, finished or not.

**G22. Channels and `<-`.** A channel is a pipe between goroutines. `<-ch` means "wait until something comes out of `ch`".
Two channels you'll use: `ticker.C` delivers a value every N seconds, and `ctx.Done()` is closed when the context is
cancelled (reading from a closed channel returns at once).

**G23. `select`: wait for whichever comes first.**

```go
select {
case <-ctx.Done():       // someone pressed Ctrl+C
	return
case <-ticker.C:         // 2 seconds passed
}                        // go around the loop again
```

Looks like `switch`, but each case is a channel. It sleeps, using no CPU, until one is ready. "Loop: work, then select on
stop-or-tick" is **the** standard shape of a Go background service; you'll see it in every Go codebase.

**G24. `sync.Mutex`: one at a time.** The loop goroutine writes "the latest report" while an HTTP request reads it. Without
care the reader can see half of the old report and half of the new one: a **data race**. A mutex is a lock:

```go
s.mu.Lock()              // wait until nobody else holds the lock, then take it
s.latest = report
s.mu.Unlock()            // give it back
```

It only works if **every** place that touches `latest` takes the lock. Go has a **race detector** (`go test -race`) that
catches you if one doesn't. It's the same idea as `SELECT … FOR UPDATE` in your ledger, but inside one program.

**The commands:** `go test ./...` tests every package (`./...` = this folder and everything below), `go vet ./...` finds
common mistakes, `gofmt -l .` lists files that aren't in the official format (no output = good), `go run . --once`
compiles and runs the program in this folder.

### 4. What we'll build (the parts and how they fit)

```text
   Anvil (local chain)                                                             bank.json
   your StableCoin proxy                                             {"balance_cents": …, "as_of": …}
          │  eth_getLogs (mints, burns), totalSupply()                                  │
          ▼                                                                             ▼
 ┌──────────────────────┐                                                   ┌──────────────────────┐
 │ chain/   Watcher     │ subagent 1                             subagent 2 │ bank/    File        │
 │  Sync() → Supply     │                                                   │  Statement()         │
 └──────────┬───────────┘                                                   └───────────┬──────────┘
            │            ┌─────────────────────────────────────────────┐                │
            └──────────▶ │ service.go   Check(): collect both, then    │ ◀──────────────┘
                         │              recon.Reconcile()  ← YOU       │
                         │ Run(): again every 2 seconds                │ ──▶  GET /status  (JSON, 503 if unknown)
                         └──────────────────────┬──────────────────────┘
                                                ▼
                                     ┌──────────────────────┐
                                     │ alert/   Alerter     │ subagent 3
                                     │  only on change      │ ──▶ the log, or a webhook
                                     └──────────────────────┘
```

`recon/` is pure math: no network, no files, no clock. That makes it easy to test and lets everything else depend on it.

### 5. How we'll test it

- **`Reconcile()`** with the paper numbers from 2a and 2f: nine cases in one table.
- **Each component alone, with fakes:** a fake node that filters logs like a real one, bank files in a temporary folder,
  a fake notifier. No test needs Anvil or the network, so CI stays fast and free.
- **The service with a fixed clock:** `now` is a field, so a test can say "it's noon on December 15".
- **For real, by hand:** your stablecoin on Anvil, acting out days 1–4 and then five incidents.
- **Break it on purpose** twice: flip the drift, and count a retried block twice.
- **CI** adds `-race` (G24). On Windows the race detector needs a C compiler, so you only run it in CI.

### 6. New words (short definitions)

- **Reserves:** the dollars (and similar safe assets) that back a stablecoin. **Supply:** how many tokens exist.
- **Reconciliation:** comparing two records of the same thing and explaining every difference.
- **Drift:** reserves − supply. **Tolerance:** how much drift we accept.
- **Proof of reserves / attestation:** evidence that the reserves exist / an accountant's signed report about them.
- **Log / topic / `eth_getLogs`:** a stored event / its searchable fields / the RPC call that finds logs.
- **Polling:** asking "anything new?" every few seconds (as opposed to being told).
- **Cursor:** "the next block I haven't read". The watcher's field `next`.
- **Fail closed:** when you don't know, say "I don't know" instead of "fine".
- **Webhook:** a URL you POST a message to; Slack and others offer them.
- **Confirmations / reorg:** waiting a few blocks, because the newest blocks can still be replaced. Not today: project 7.4.
- **Subagent:** a second Claude, started by Claude Code, with its own empty context, that does one task and reports back.

### 7. Today's Claude Code technique: parallel subagents

In the Timelock project you wrote a custom subagent that **reviewed**. Today three subagents **build**, at the same time.
That only works if they can't get in each other's way:

1. **A contract first.** Each subagent starts with an **empty context**: it can't see your conversation or the other two.
   So before any of them starts, you write down the exact names and types they must deliver (`COMPONENTS.md`).
   If one calls the field `Total` and another expects `TotalSupply`, nothing fits together.
2. **One folder each.** Two agents editing one file overwrite each other.
3. **Shared files belong to the main session.** `go.mod` is shared, so you add the dependency *before* you split.
4. **You check at the seams.** Each subagent says "done, tests pass". Whether the parts fit, only the compiler and you know.

When is it worth it? When the parts are independent and each takes a few minutes. Three subagents use about three times
the tokens, so for a small change in one file it's slower and more expensive than just asking.

### 8. Time

| Part | Steps | Real time (about) |
|---|---|---|
| A (day 1) | 0 repo + your stablecoin on Anvil, 1 you type `Reconcile()`, 2 three parallel subagents | 2.5 h |
| B (day 2) | 3 connect it and act out days 1–4, 4 the always-on service + five incidents, 5 README, INTERVIEW | 2.5 h |

---

## How to use this guide with Claude Code

Every step has **Learn**, **Predict** (write your guess first), **Prompt** (type it into Claude Code in **plan mode**:
`Shift+Tab` until you see `⏸ plan mode on`; read the plan, ask "why?" about any Go line you don't understand, then
approve), **You check**, **Done when** and **Commit**. Inside Claude Code, `!` runs a command yourself.

You'll use up to **three Git Bash windows**: **① chain** (Anvil, leave it alone), **② work** (commands and Claude Code),
**③ service** (from Step 4). Docker isn't needed today.

---

# Part A (day 1): the coin, the decision, and the components

## Step 0 — The repo, and your own stablecoin on a local chain (about 40 min)

**Learn.** `/new-project` creates the Go repo. Then you deploy **your** `upgradeable-stablecoin` to Anvil (a fake Ethereum
on your PC, gone when you close it) and mint the first 1,000. Finally you look at a raw mint event, because that's what
your service will read.

**Window ②**, in the folder where you keep your project repos (not inside another repo):

```bash
go version
anvil --version
ls upgradeable-stablecoin/src
claude
```

**What you should see:** two versions, then `StableCoin.sol  StableCoinV2.sol`. (If the folder isn't there:
`git clone --recursive https://github.com/Syriacode/upgradeable-stablecoin`.)

**Prompt:**
> /new-project Stablecoin reserve service

Accept or choose the name **`reserve-service`**, language **`go`**. When CI is green, `/exit`, then `cd reserve-service`
and save **this file** there as `GUIDE.md`.

**Window ①:**

```bash
anvil
```

**What you should see:** ten accounts with keys (public test keys, never use them for real money) and
`Listening on 127.0.0.1:8545`. Leave it running.

**Window ②**, deploy the coin. `--unlocked` means Anvil signs for its own accounts, so you type no private key:

```bash
cd ../upgradeable-stablecoin
ADMIN=0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 forge script script/Deploy.s.sol --rpc-url http://127.0.0.1:8545 --broadcast --unlocked --sender 0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266
cd ../reserve-service
```

**What you should see:** `Proxy (use this): 0xe7f1725E7734CE288F8367e1Bb143E90bb3F0512` and
`ONCHAIN EXECUTION COMPLETE & SUCCESSFUL`. On a **fresh** Anvil the address is always this one, because it's computed from
the sender and its transaction count. If yours differs, Anvil wasn't fresh: stop it with Ctrl+C, start it and deploy again.

You'll send many transactions today, so make two small helpers (copy the whole block):

```bash
mkdir -p scripts
cat > scripts/demo.sh <<'EOF'
# Helpers for the local demo. Load them with:  source scripts/demo.sh
export ETH_RPC_URL=http://127.0.0.1:8545
export ADMIN=0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 # Anvil account 0
export ALICE=0x70997970C51812dc3A010C7d01b50e0d17dc79C8 # Anvil account 1
export TOKEN=0xe7f1725E7734CE288F8367e1Bb143E90bb3F0512 # the StableCoin proxy on a fresh Anvil

# tx "function(types)" args...   sends a transaction to the token as ADMIN
tx() { cast send "$TOKEN" "$@" --unlocked --from "$ADMIN" > /dev/null && echo "ok, block $(cast block-number)"; }

# bank <cents>   writes a fresh bank statement
bank() { echo "{\"balance_cents\": $1, \"as_of\": \"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"}" > bank.json; }
EOF
echo "bank.json" >> .gitignore
source scripts/demo.sh
```

`source` runs the file **in this window**, so the helpers exist here. Repeat it in every new window that needs them.

Now day 1 of the story. The minter needs its role and an allowance first (your own safety design from that project):

```bash
tx "grantRole(bytes32,address)" $(cast keccak MINTER_ROLE) $ADMIN
tx "setMinterAllowance(address,uint256)" $ADMIN 10000000000
tx "mint(address,uint256)" $ADMIN 1000000000
bank 100000
cast call $TOKEN "totalSupply()(uint256)"
```

**What you should see:** three `ok, block N` lines (the mint is in block 4; with some Foundry versions block 5, then add 1
to the block numbers in this guide), then `1000000000 [1e9]`: 1,000 dollars in units (2c).

**Predict:** look at 2b. In the mint's log, what are `topics[1]` and `topics[2]`, and where is the amount?

```bash
cast logs --address $TOKEN --from-block 0 "Transfer(address indexed,address indexed,uint256)"
```

**What you should see:**

```text
  blockNumber: 4
  data: 0x000000000000000000000000000000000000000000000000000000003b9aca00      ← the amount
  topics: [
  	0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef      ← Transfer
  	0x0000000000000000000000000000000000000000000000000000000000000000      ← from: zero, so it's a mint
  	0x000000000000000000000000f39fd6e51aad88f6f4ce6ab8827279cfffb92266      ← to: ADMIN
  ]
```

`cast --to-dec 0x3b9aca00` prints `1000000000`. This is all your service has to understand.

**Done when:** `totalSupply` is `1000000000`, `cat bank.json` shows `100000` cents, and `go test ./...` prints `ok`.

**Commit:** `git add . && git commit -m "Add GUIDE.md and demo helpers"`.

---

## Step 1 — You type `Reconcile()` (about 50 min)

**Learn.** Claude prepares the `recon` package: the types, the helpers, the test table and an empty `Reconcile()`. You type
the body. First, look at the shapes you'll work with. This is Go you should be able to read after section 3:

```go
// Snapshot is everything we know at one moment.
type Snapshot struct {
	Block        uint64        // the block all three token numbers were read at
	Minted       *big.Int      // sum of all mint events, in token units
	Burned       *big.Int      // sum of all burn events, in token units
	TotalSupply  *big.Int      // what the contract itself says
	ReserveCents int64         // the bank balance, in cents
	ReserveAge   time.Duration // how old the bank statement is
}
```

A struct (G6) with public fields (G3: capitals). Token amounts are `*big.Int` (G15) because they come from a `uint256`. The
bank's cents fit in an `int64`. The age is a `Duration` (G18), so this package never asks what time it is.

```bash
claude -n reserve
```

**Prompt (plan mode):**
> Read @GUIDE.md (Project overview only). In CLAUDE.md add: a "Learning Go" section (I know Python and Solidity well and
> I'm very new to Go; explain every Go feature when it appears, compared with Python or Solidity, and point to the matching
> row G1–G24 in section 3 of GUIDE.md; one hint at a time when I ask for a hint); a "Rules" section (amounts are token units
> in *big.Int, converted from cents only in recon.CentsToUnits; never floats; tests never need a network; run go test
> -count=1 ./..., go vet ./... and gofmt -l . after changes); and "GUIDE.md: stablecoin reserve service" in the Plan
> section. Change nothing else.

**Prompt (plan mode):**
> Create recon/recon.go (package recon) from sections 2 and 4 of @GUIDE.md: type Status string with constants StatusOK,
> StatusMismatch, StatusStale, StatusUnder, StatusOver (values "OK", "MISMATCH", "STALE", "UNDER", "OVER"); the Snapshot
> struct exactly as in Step 1 of the guide; Limits {ToleranceCents int64; MaxAge time.Duration}; Report {Status Status;
> Block uint64; FromEvents, Supply, Reserves, Drift *big.Int}; CentsToUnits(cents int64) *big.Int (× 10,000);
> FormatUSD(units *big.Int) string with a sign and always 6 decimals (-500.000000, -0.010000); a String() method on Report:
> "UNDER block=6 supply=1300.000000 events=1300.000000 reserves=800.000000 drift=-500.000000". Write
> func Reconcile(s Snapshot, lim Limits) Report as a stub that returns Report{}; I'll type the body.
> Then recon/recon_test.go: a table-driven TestReconcile with tolerance 100 cents and max age 24h: the four days from 2a;
> exactly at the tolerance (supply $1,000, 99,900 cents, OK); one cent past it (99,899 cents, UNDER); an old statement
> (25h, STALE); missed events (minted 500, supply 1000, MISMATCH); mismatch wins over stale. Check status and drift, and
> don't crash when Drift is nil. Also small tests for CentsToUnits and FormatUSD.

**You check** in `recon/recon_test.go`: `tests := []struct{ … }{ … }` is a list of rows without a named type; `for _, tc :=
range tests` with `t.Run(tc.name, …)` runs each as a subtest (G13). Find the row for day 4 and compare it with 2a.

**Predict:** the stub returns `Report{}`. By G5, what are its `Status` and its `Drift`?

```bash
go test ./recon/
```

**What you should see:** nine failing subtests such as `TestReconcile/day_1_backed`, with an **empty** status and a `nil`
drift: the zero values. The other two tests pass.

**Now type this yourself** in `recon/recon.go`, replacing the stub:

```go
// Reconcile decides whether the tokens are backed. It only does math: no network, no clock.
func Reconcile(s Snapshot, lim Limits) Report {
	fromEvents := new(big.Int).Sub(s.Minted, s.Burned)
	reserves := CentsToUnits(s.ReserveCents)
	drift := new(big.Int).Sub(reserves, s.TotalSupply)

	var status Status
	switch {
	case fromEvents.Cmp(s.TotalSupply) != 0:
		status = StatusMismatch // we can't trust our own supply number
	case s.ReserveAge > lim.MaxAge:
		status = StatusStale // we can't trust the bank number
	case drift.CmpAbs(CentsToUnits(lim.ToleranceCents)) <= 0:
		status = StatusOK
	case drift.Sign() < 0:
		status = StatusUnder
	default:
		status = StatusOver
	}

	return Report{
		Status: status, Block: s.Block, FromEvents: fromEvents,
		Supply: s.TotalSupply, Reserves: reserves, Drift: drift,
	}
}
```

**Line by line:**
- `func Reconcile(s Snapshot, lim Limits) Report`: two inputs, one result, **no error** (G8). Math on good inputs can't fail.
- `fromEvents := new(big.Int).Sub(s.Minted, s.Burned)`: a fresh number, filled with minted − burned (G15). Writing
  `s.Minted.Sub(s.Minted, s.Burned)` would give the same answer **and destroy the caller's total**: even though `s` is a
  copy (G14), its `Minted` field is a pointer, and a copied pointer still points to the same number.
- `var status Status`: declared without a value, so it's `""` for now (G4, G5). The `switch` fills it.
- `switch { case …: }`: the table from 2f, top to bottom, first match wins (G16).
- `fromEvents.Cmp(s.TotalSupply) != 0`: "are they different?" Not `fromEvents != s.TotalSupply`, which compares addresses.
- `s.ReserveAge > lim.MaxAge`: a normal `>`, because a `Duration` is a plain number inside.
- `drift.CmpAbs(…) <= 0`: |drift| ≤ tolerance, so one line covers both directions.
- `return Report{Status: status, …}`: a struct with its fields named. A field you forget gets its zero value, silently.

```bash
gofmt -w recon/
go test ./recon/ -v
```

**What you should see:** nine `--- PASS` subtests, then `ok`.

**Break it on purpose:** swap the drift to `Sub(s.TotalSupply, reserves)`. **Predict** which of the nine fail.
**What you should see:** four: days 2 and 4 and both tolerance cases. `day_4_unbacked_mint` says `Status = OVER, want UNDER`:
the service would call the worst case harmless. Undo it.

**Done when:** `go test ./... && go vet ./... && gofmt -l .` shows `ok` lines and nothing after them.

**Commit:** `Reconcile: compare events, totalSupply and reserves` (`recon/`, `CLAUDE.md`).

---

## Step 2 — Three subagents build three components at once (about 60 min)

**Learn.** Section 7's recipe: shared things first, then the contract, then split. Do the shared thing yourself (use your
Chain reader's version of go-ethereum; it's already on your disk):

```bash
go get github.com/ethereum/go-ethereum/ethclient@v1.17.10
```

`go get` adds it to `go.mod` and `go.sum` (G1). Don't run `go mod tidy` yet: it removes what no code uses, and no code does.

Now the contract. Copy this block, then **read it**: it's the whole design in 60 lines of Go without any function bodies.

```bash
cat > COMPONENTS.md <<'EOF'
# Component contract

Three packages, built separately. Names, types and signatures must match exactly. Rules for every component:
work only inside your own folder; don't touch go.mod, go.sum, recon/ or another component; don't commit; write tests
that need no network and no Anvil; finish with `go test ./<folder>/`, `go vet ./<folder>/` and `gofmt -l <folder>`.
Wrap errors with %w and a short context. Comment the Go for someone who knows Python and is new to Go.

## chain/ : mints, burns and supply from the node

    // Client is the part of *ethclient.Client we use, so tests can pass a fake.
    type Client interface {
        BlockNumber(ctx context.Context) (uint64, error)
        FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error)
        CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error)
    }
    type Supply struct {
        Block  uint64
        Minted *big.Int // running sum of mint events
        Burned *big.Int // running sum of burn events
        Total  *big.Int // totalSupply() at Block
    }
    func NewWatcher(client Client, token common.Address, startBlock uint64) *Watcher
    func (w *Watcher) Sync(ctx context.Context) (Supply, error)
    var ErrNoContract, ErrChainWentBack error

- Sync asks for the block number once (head), reads all blocks from its cursor to head, then totalSupply() AT head.
- Two FilterLogs calls per range: mints [Transfer, zero], burns [Transfer, any, zero]. At most 1,000 blocks per call.
- Add to the running totals and move the cursor only after BOTH calls for a range worked. After an error, the next Sync
  reads that range again and counts it once.
- Return copies of the running totals, so a Supply never changes after it was returned.
- totalSupply() returning anything but 32 bytes: ErrNoContract. head before the last block read: ErrChainWentBack.
- Tests: a fake node that filters by range and topics. Normal transfers don't count; two Syncs count once; an error in the
  burns call, then a retry, counts once; 2,500 blocks become 3 ranges; both errors.

## bank/ : the reserve balance from a JSON file

    type Statement struct {
        BalanceCents int64
        AsOf         time.Time
    }
    type File struct{ Path string }
    func (f File) Statement(ctx context.Context) (Statement, error)
    var ErrBadStatement error

- File format: {"balance_cents": 100000, "as_of": "2026-12-15T16:00:00Z"}. Read the file again on every call.
- A missing field, an unknown field, a decimal number, a negative balance or broken JSON: ErrBadStatement. A missing
  field must never become 0: decode into pointers and check for nil.
- Tests: a good file, each bad file (table-driven), a file that doesn't exist (os.ErrNotExist).

## alert/ : tell a human when the status changes

    type Notifier interface {
        Notify(ctx context.Context, text string) error
    }
    type Alerter struct{ /* private fields */ }
    func New(n Notifier) *Alerter
    func (a *Alerter) Handle(ctx context.Context, r recon.Report) error
    type Log struct{}                                  // a Notifier that uses log.Print
    type Webhook struct { URL string; Client *http.Client } // a Notifier that POSTs {"text": "..."}

- Assume OK before the first report. Send only when the status differs from the last one SENT:
  "ALERT " + r.String(), or "RECOVERED " + r.String() when it's OK again.
- If Notify fails, return the error and don't remember the status, so the next Handle tries again.
- Webhook: any answer that isn't 2xx is an error.
- Tests: OK OK UNDER UNDER UNDER STALE OK OK sends 3 messages; a failed send is retried; Webhook with httptest.
EOF
git add . && git commit -m "Component contract and go-ethereum"
```

Committing first gives you a clean line: everything after this is the subagents' work.

**Predict:** three agents run at once. Which one will finish last, and why? Which one depends on your Step 1 code?

**Prompt (plan mode first; when you approve the plan, choose the option that accepts edits, so you aren't asked about every file):**
> Build the three components in @COMPONENTS.md with three general-purpose subagents running in parallel, one per component:
> chain, bank and alert. Start all three at the same time. Give each one only its own section plus the rules at the top,
> and tell it to read recon/recon.go if it needs Report. Don't write component code yourself. When all three are done, run
> go vet ./..., go test -count=1 ./... and gofmt -l . yourself, then show me a table: component, files, number of tests,
> and anything it did differently from the contract.

**What you should see:** Claude starts three subagents in the background. Type **`/tasks`** to see them; open one with
`Enter` and watch it work. If one needs permission, the question appears in your main session with the **name of the
subagent** that asks. (Why approve the plan first? Subagents inherit plan mode from the main session, and an agent in plan
mode can't write files.)

**You check** (about 25 minutes; this is the real work of this step). First the borders:

```bash
git status --short
go test -count=1 ./...
```

**What you should see:** only `alert/`, `bank/` and `chain/` are new, and `ok` for five packages (these three, `recon` and the
template's `main`). Anything else changed? Ask why. Now read the code. In each file, find the line and explain it out loud:

**`chain/chain.go`, the function `Sync`:**
- `func (w *Watcher) Sync(…)`: a pointer receiver (G12, G14). What would break without the `*`? (Each call would update a
  copy: the cursor would never move, and every Sync would start from the beginning.)
- `[][]common.Hash{{transferTopic}, nil, {zeroTopic}}`: a list of lists. Position 0 must be Transfer, position 1 can be
  anything (`nil`), position 2 must be zero. That's "burns" from 2b.
- Find where the totals and the cursor change. Is it **after both** `FilterLogs` calls succeeded?
- The returned `Supply`: is it `new(big.Int).Set(w.minted)` (a copy) or `w.minted` (the live pointer, G14)?

**`bank/bank.go`, the function `Statement`:**
- `*int64` in the private struct. A plain `int64` would turn a missing `balance_cents` into `0` (G5): "the bank is empty",
  a false alarm, or in another program "you owe nothing". A pointer is `nil` when the field is missing: you can tell.
- `` `json:"balance_cents"` `` is a **struct tag**: the JSON name of the field. `defer file.Close()` is G20.

**`alert/alert.go`, the function `Handle`:**
- Find the line that remembers the status. Is it **after** the error check of `Notify`?
- `Log` and `Webhook` both fit `Notifier` (G17). Where does the code say so? (Nowhere. That's the point.)

Ask Claude about anything you can't explain, one line at a time: *"In chain.go, explain this line for a Python programmer: …"*.

**Break it on purpose.** Type:
> In chain/chain.go, add the mints to w.minted immediately after the mints call, before the burns call, and nowhere else.
> Run go test ./chain/ and explain the failure. Then put the code back exactly
> as it was and run the tests again.

**What you should see:** the retry test fails with **minted 2000** instead of 1000. The burns call failed once, the range was
read again, and the mint was counted twice. A network hiccup would have invented $1,000. All green after the undo.

**Done when:** `go test -count=1 ./... && go vet ./... && gofmt -l .` is clean, and you can point to the line in each file above.

**Commit:** `Add chain watcher, bank statement and alerter`, then `git push`. CI is green.

> **Stop here. Part A is done when** all five packages pass, CI is green, and you've read `Sync`, `Statement` and `Handle`
> once. The parts exist, but nothing connects them yet. Tomorrow.

---

# Part B (day 2): the service

Before you start: re-read the overview and answer **Check your understanding**. If Anvil was closed overnight, its chain is
gone. Start it again (window ①), then in window ② repeat from Step 0: the `forge script` deploy, `source scripts/demo.sh`, the three
`tx` lines and `bank 100000`. If Anvil is still running, only run `source scripts/demo.sh` and `bank 100000`, so the statement is
fresh.

## Step 3 — Connect the parts and act out days 1–4 (about 50 min)

**Learn.** Two files in the root folder (package `main`):
- **`service.go`** has a `Service` with a `Check()` method: get the supply, get the statement, call your `Reconcile()`, tell
  the alerter. It doesn't name `chain.Watcher` or `bank.File`. It asks for three small interfaces (G17), so tests can pass
  fakes. The compiler now checks the seams: if a subagent had changed a signature, this is where you'd find out.
- **`main.go`** reads the command-line flags, builds the real parts and plugs them in. This is called **wiring**.

One trick to notice: the struct has a field `now func() time.Time`. In Go, a function is a value you can store, like in
Python. `main` stores `time.Now`; a test stores a function that always returns noon on December 15. No test has to wait 24 hours
to see STALE.

**Prompt (plan mode):**
> Read @GUIDE.md sections 2 and 4, @COMPONENTS.md and the packages. Create service.go (package main): interfaces
> SupplySource (Sync), ReserveSource (Statement) and Alerter (Handle) with the signatures of our components; a Service struct
> with private fields supply, reserves, alerter, limits and now (func() time.Time); Check(ctx) (recon.Report, error) that
> syncs the supply, reads the statement, computes the age with now, calls recon.Reconcile and passes the report to the
> alerter. Prefix errors with "chain:" or "bank:" using %w. Replace main.go: flags --rpc (default http://127.0.0.1:8545),
> --token (required, checked with common.IsHexAddress), --start-block (0), --bank (bank.json), --tolerance-cents (100),
> --max-age (24h), --webhook (empty = alert.Log) and --once: check once with a 10-second timeout, print the report, and exit
> with code 1 unless the status is OK. Without --once, say it isn't built yet. Keep main() tiny and put the work in
> run() error. Delete main_test.go. Add service_test.go with fakes and a fixed clock: an unbacked mint gives UNDER with drift
> -500, a 25-hour-old statement gives STALE, and errors from the chain and the bank come back wrapped. Run go mod tidy at the end.

**You check:**
- `main.go`: `flag.String("token", "", "…")` returns a **pointer** to a string (G14), so the code uses `*token`. Why a
  pointer? The value is only filled in later, by `flag.Parse()`.
- `main.go`: `if err := run(); err != nil`: declare and check in one line; `err` exists only inside this `if`.
- `service.go`: `s.now().Sub(statement.AsOf)`: the parentheses after `now` matter. `s.now` is the function, `s.now()` calls it.
- `go.mod`: after `go mod tidy`, go-ethereum no longer has `// indirect`, because your code imports it now.

**Now the story.** Day 1 is already on the chain:

```bash
go run . --token $TOKEN --once
```

**What you should see:**

```text
OK block=4 supply=1000.000000 events=1000.000000 reserves=1000.000000 drift=0.000000
```

That's your Solidity contract and your Go service agreeing. **Day 2:** the customer returns 200 tokens and you burn them, but
the bank hasn't sent the wire yet.

**Predict** the whole line before you run it: status, supply, drift, sign.

```bash
tx "burn(uint256)" 200000000
go run . --token $TOKEN --once
```

**What you should see:** `OVER block=5 supply=800.000000 events=800.000000 reserves=1000.000000 drift=200.000000`, with an
`ALERT OVER …` log line before it, and `exit status 1` at the end (Go's way of printing the exit code; a script or cron job
can act on it). **Day 3:** the wire goes out.

```bash
bank 80000
go run . --token $TOKEN --once
```

`OK block=5 supply=800.000000 …`. Now pretend you started watching too late, after the mint:

```bash
go run . --token $TOKEN --once --start-block 5
```

**What you should see:** `MISMATCH block=5 supply=800.000000 events=-200.000000 reserves=800.000000 drift=0.000000`. Look
closely: the **drift is zero**. Without the second count from 2d, this run would have said OK while having missed a $1,000
mint. Two more, to see the errors:

```bash
go run . --token $ADMIN --once
mv bank.json b.json; go run . --token $TOKEN --once; mv b.json bank.json
```

**What you should see:** `chain: no token contract at this address: 0xf39F…` and `bank: open bank statement: open bank.json: …`
(Windows words the last part its own way). Read them from left to right: each `%w` (G10) added its context in front.

**Done when:** you saw OK, OVER, OK and MISMATCH from the real contract, and the tests, vet and gofmt are clean.

**Commit:** `Service.Check and a one-shot command`.

---

## Step 4 — Always on: a loop, a status page, and five incidents (about 60 min)

**Learn.** A one-shot check can't wake anyone. Now the program does two things **at once**: a loop that checks every 2
seconds, and a small web server that answers `GET /status`. This is where Go shines, and where section 3's last part
(G21–G24) comes to life. Re-read those four now. The heart is this loop, the standard shape of every Go service:

```go
ticker := time.NewTicker(every)    // a channel that delivers a value every 2 seconds
defer ticker.Stop()
for {                              // Go has only "for"; with nothing after it, it's "while True"
	// … check once, with a timeout, and log the result …
	select {
	case <-ctx.Done():             // Ctrl+C
		return
	case <-ticker.C:               // 2 seconds passed: around again
	}
}
```

The **status page** must fail closed (2e). If the last check failed, the old report may still say OK, but nobody knows if it's
still true. So `/status` answers **503** with `{"status":"UNKNOWN"}` before the first check and after any failed one.

**Predict:** the loop writes the latest report while a request reads it. What could a request see without a mutex?

**Prompt (plan mode):**
> Make the service run all the time. In service.go: private fields latest (recon.Report), checkedAt and lastErr guarded by a
> sync.Mutex mu, set in Check with the lock held only for the assignments, never during network calls; Run(ctx, every) with a
> ticker and select as in Step 4 of @GUIDE.md: check immediately, then every interval, with a 10-second timeout per check,
> logging the report or "check failed: …" and continuing after errors; handleStatus: 200 with JSON status, block, supply_usd,
> reserves_usd, drift_usd (strings from FormatUSD) and checked_at, or 503 {"status":"UNKNOWN"} before the first check and when
> the last check failed. In main.go: flags --every (2s) and --addr (127.0.0.1:8090); without --once, signal.NotifyContext
> for Ctrl+C, Run in a goroutine, GET /status on http.ServeMux, and close the server when ctx is cancelled. Tests: 503 before
> the first check, 200 after a good one, 503 after a failed one; 200 Checks and 200 status requests in two goroutines; Run
> returns after cancel. In .github/workflows/ci.yml change the test command to go test -race -count=1 ./...

**You check:**
- `go service.Run(ctx, …)` in `main.go`: one `go` (G21), and the next line continues at once. Then `ListenAndServe` waits.
- Find every place that reads or writes `latest`. Is each one between `Lock()` and `Unlock()`? Is a network call ever made
  while the lock is held? (It mustn't be: a slow node would freeze `/status`.)
- The amounts in the JSON are **strings**. Why? (JavaScript turns JSON numbers into floats. 2c: never floats.)

**Run it.** Open **window ③**, `cd` to `reserve-service`:

```bash
source scripts/demo.sh
bank 80000
go run . --token $TOKEN --max-age 2m
```

**What you should see:** `status API on http://127.0.0.1:8090/status`, then an `OK block=5 …` line every 2 seconds. Windows may ask
about the firewall; you can cancel, because the server only listens on your own PC. `--max-age 2m` makes the statement go stale
after two minutes instead of 24 hours, so be ready.

**Five incidents.** Do these in window ② and watch window ③. Write your prediction for each first:

| # | What happens | Type in window ② | What you should see in window ③ |
|---|---|---|---|
| 1 | **Day 4:** 500 minted without dollars | `bank 80000; tx "mint(address,uint256)" $ADMIN 500000000` | **one** `ALERT UNDER … drift=-500.000000`, then plain `UNDER` lines |
| 2 | The $500 deposit arrives | `bank 130000` | `RECOVERED OK … supply=1300.000000 … drift=0.000000` |
| 3 | A normal payment | `tx "transfer(address,uint256)" $ALICE 250000000` | the block goes up by 1, supply doesn't move, no alert |
| 4 | The bank feed dies | nothing, for 2 minutes | `ALERT STALE`, although the drift is still `0.000000` |
| 5 | The node dies | Ctrl+C in window ① | `check failed: chain: get block number: …` and the program **keeps running** |

During each one, ask the status page from window ②:

```bash
curl -i http://127.0.0.1:8090/status
```

**What you should see:** in incident 1, `200 OK` with `"status":"UNDER"` and `"drift_usd":"-500.000000"`: the *service* works, the
*coin* doesn't. In incident 5, `503 Service Unavailable` and `{"status":"UNKNOWN"}`. That difference matters: 200 means "I know",
503 means "I don't".

(If you see a single `check failed: bank: bad bank statement` while you run `bank …`, the service read the file in the same
millisecond it was being written. The next check is fine. Real feeds write a new file and rename it.)

Stop the service with Ctrl+C in window ③: `stopped`. That's `ctx.Done()` doing its work.

**One more thought experiment, worth 2 minutes:** if you start Anvil again while the service runs, the new chain is at block 0, but
the cursor is at 8. Which of the two errors in `COMPONENTS.md` is that? (`ErrChainWentBack`. Restart the service.)

**Done when:** you saw all five incidents, tests, vet and gofmt are clean, and after `git push` CI is green **with `-race`**.

**Commit:** `Run continuously with a status API; race tests in CI`.

*Optional: skip if you're over time.* See the race detector work: on a branch, ask Claude to remove the `Lock` and `Unlock` lines,
push the branch and read the CI log. You'll find `WARNING: DATA RACE` with the two lines that touched the same field. Delete the branch.

---

## Step 5 — README, INTERVIEW and the last push (about 40 min)

**Learn.** The code works; now make it explainable. Start with a clean context (Level up 26).

```text
/clear
```

**Prompt (plan mode):**
> Read @GUIDE.md (Project overview only), @COMPONENTS.md and all .go files. Fill in README.md: keep the title; a 4-line "What
> it does"; the diagram from section 4, simplified; the table of the five statuses with what a person should do for each; run
> commands (tests, --once, always on, and how to set up the local demo with scripts/demo.sh); "Design decisions" (two counts of
> the supply at the same block; pure Reconcile function; cents converted in one place; alert on change and retry failed sends;
> 503 when unknown; interfaces as seams); "Known limitations" (local chain only and no protection against reorgs, so a real
> one should read finalized blocks; the cursor lives in memory, so a restart reads everything again from --start-block; the
> bank statement is a file we trust, and an as_of in the future never goes stale; an UNDER that gets worse doesn't alert again;
> nobody watches the watcher; this is not an audit). Then replace INTERVIEW.md with 5 questions and model answers, spoken style,
> 4–8 sentences each:
> 1. How would you know if a stablecoin isn't fully backed?
> 2. Why count the supply from events and from totalSupply, and why at the same block?
> 3. Your alert fires: UNDER by $500. What are the first things you check?
> 4. How do you keep a polling service from counting an event twice or missing one?
> 5. How do the goroutines in this service share data safely, and how do you stop it cleanly?
> Use only facts from the code and the overview. Run go test -count=1 ./... once at the end.

**You check:**
- Copy each run command from the README into a terminal. Does it work as written?
- Say answer 3 out loud. A strong answer separates "is the alert right?" (is the statement recent? do events and
  `totalSupply()` agree? which mint transaction, by which minter?) from "what do we do?" (pause minting, as your contract can,
  then find the deposit or burn the excess).
- Pick one sentence about Go in answer 5 that you couldn't have written yourself, and have Claude explain it until you could.

**Done when:** tests, vet and gofmt are clean, everything is pushed, and CI is green:

```bash
gh run watch $(gh run list --branch main --limit 1 --json databaseId --jq '.[0].databaseId') --exit-status
```

**Commit:** `Add README and INTERVIEW for the reserve service`, then `git push`.

---

## Check your understanding (answer these on day 2, before Part B)

1. Supply is 2,500,000,000 units and the bank has 249,950 cents. What is the drift in dollars, and the status with a $1.00
   tolerance?
   <details><summary>Answer</summary>Supply = $2,500.00; reserves = $2,499.50; drift = −$0.50. That's within the tolerance, so
   OK.</details>

2. Events add up to 800, `totalSupply()` is 1,300, the bank has $1,300 and the statement is fresh. Which status? Why not OK?
   <details><summary>Answer</summary>MISMATCH. The drift is zero, but we missed 500 tokens of events, so we can't explain our
   own supply number. Maybe the start block is wrong, or the node returned an incomplete answer. Find out before trusting
   anything else.</details>

3. What does `a.Sub(a, b)` do that `new(big.Int).Sub(a, b)` doesn't?
   <details><summary>Answer</summary>It overwrites `a`. If `a` is someone else's running total (a pointer you were given), you've
   just changed their number. `new(big.Int)` puts the result in a fresh one.</details>

4. A bank file says `{"as_of": "2026-12-15T16:00:00Z"}` and nothing else. What would a plain `int64` field give you, and what
   does our code do?
   <details><summary>Answer</summary>`0`, Go's zero value: "the bank is empty", and a false UNDER alert. Our code decodes into a
   `*int64`, sees `nil`, and returns `ErrBadStatement`: "I don't know" instead of a wrong number.</details>

5. Why does the alerter remember the new status only **after** a successful send?
   <details><summary>Answer</summary>If it remembered first and the send failed, the next check would see "no change" and stay
   silent. The one alert that matters would be lost.</details>

6. Find the hole: a statement arrives with `as_of` set to the year 2036 by mistake. What does the service say for the next ten
   years?
   <details><summary>Answer</summary>Its age is negative, which is never greater than the limit, so it never becomes STALE. It's
   in "Known limitations". A fix would be one more check: reject a date more than a few minutes in the future.</details>

7. What must be true before you split work between parallel subagents?
   <details><summary>Answer</summary>The parts are independent, each has its own folder, shared files are done first, and the exact
   names and types between the parts are written down, because the subagents can't see each other or your conversation.</details>

---

## Level up

**27. Split the work only after you've written the contract.** Parallel subagents start with an empty context, so put the exact
names, types and rules in a committed file, do the shared files (`go.mod`) yourself first, and give each agent one folder. Watch them
with `/tasks`, and approve the plan before they start, because they inherit plan mode. Then check the seams yourself: `git status` for
the borders, the compiler for the signatures, and one break-it-on-purpose test per component for the logic. If the parts share a
file or take two minutes, don't split. (Phase 4)

When you've pushed, tell your roadmap chat **"done"** with the repo link.
