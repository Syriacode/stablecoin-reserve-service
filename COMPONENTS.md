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
