# Interview questions: stablecoin-reserve-service

## Q1. How would you know if a stablecoin isn't fully backed?

Answer: I compare two numbers that live in two systems: the token supply on the chain and the reserve balance at the
bank. Drift is reserves minus supply, and I convert the bank's cents to token units in one function so I'm never
comparing cents with millionths. If the drift is negative by more than the tolerance, one dollar by default, the coin is
under-backed. Before I believe that, my events have to agree with `totalSupply()` and the bank statement has to be
recent, otherwise the answer is `MISMATCH` or `STALE`. I'd also say what this doesn't prove: it matches a number in a
statement against the chain, not that the bank is solvent or honest. For that, real issuers add a monthly examination by
an accounting firm.

## Q2. Why count the supply from events and from totalSupply, and why at the same block?

Answer: The two counts check each other. Mints are transfers from the zero address and burns are transfers to it, so
minted minus burned should equal `totalSupply()`. If they differ, my view is wrong, for example because I started
reading too late or the node returned an incomplete answer. In the demo, starting after the first mint gives events of
−200 against a supply of 800, while the drift is zero, so a single count would have said `OK`. Both have to be read at
the same block, because a mint landing between the two reads would look like a mismatch that never existed. So the
watcher asks for the head block once and uses that number for everything.

## Q3. Your alert fires: UNDER by $500. What are the first things you check?

Answer: First, is the alert right? An `UNDER` already means the statement was within the age limit and the events agreed
with `totalSupply()`, but I'd still confirm the balance and its `as_of` with the bank. Then I'd find the mint
transaction behind the $500 and which minter sent it. If it's real, I stop that minter by setting its allowance to zero,
or pause the contract, knowing that pause stops every transfer too. Then we either find the missing deposit or burn the
excess tokens. I'd keep watching the status page myself, because this alerter doesn't send a second message if the
shortfall grows.

## Q4. How do you keep a polling service from counting an event twice or missing one?

Answer: The watcher keeps a cursor, which is the next block it hasn't read. It reads from the cursor to the head in
ranges of at most 1,000 blocks, with one query for mints and one for burns. It adds to the totals and moves the cursor
only after both queries succeed, so a failed range is read again and counted once. To detect a miss, it compares the
running totals with `totalSupply()` and reports `MISMATCH`, although misses that cancel each other out would slip
through. The cursor is only in memory, so a restart rebuilds the totals from the start block. If the head goes behind
what I've read, the check fails, but I don't protect against reorgs in general, and a real service should read finalized
blocks.

## Q5. How do the goroutines in this service share data safely, and how do you stop it cleanly?

Answer: One goroutine runs the check loop, and the HTTP server handles each status request in its own goroutine. They
share the latest report, the time it was made and the last error, all guarded by one `sync.Mutex`. The lock is held only
to assign or copy those fields, never during a network call, so a slow node can't freeze `/status`. CI runs the tests
with the race detector. To stop, `signal.NotifyContext` cancels a context on Ctrl+C. The loop sees `ctx.Done()` in its
`select` and returns, another goroutine shuts the HTTP server down with a five-second limit, and the program waits for
the loop to finish before it exits.
