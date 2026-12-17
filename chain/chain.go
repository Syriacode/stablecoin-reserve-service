// Package chain reads mints, burns and totalSupply() from an Ethereum node.
package chain

import (
	"context" // carries timeouts and cancellation, passed as the first argument by convention
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// Client is the part of *ethclient.Client we use, so tests can pass a fake.
// An interface is like a Python typing.Protocol: any type that has these
// methods fits, without saying so.
type Client interface {
	BlockNumber(ctx context.Context) (uint64, error)
	FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error)
	CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error)
}

// Supply is what the chain says at one block.
type Supply struct {
	Block  uint64
	Minted *big.Int // running sum of mint events
	Burned *big.Int // running sum of burn events
	Total  *big.Int // totalSupply() at Block
}

// These are fixed values that callers can test for with errors.Is, which is
// Go's version of "except SomeError".
var (
	ErrNoContract    = errors.New("no token contract at this address")
	ErrChainWentBack = errors.New("chain head is before the last block read")
)

// maxBlocks is the most blocks one FilterLogs call may cover.
const maxBlocks = 1000

var (
	// The first topic of an event log is the hash of the event's signature.
	transferTopic = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))
	// A function call starts with the first 4 bytes of the signature's hash.
	totalSupplySelector = crypto.Keccak256([]byte("totalSupply()"))[:4]
)

// Watcher remembers how far it has read, so each event is counted once.
// Lowercase fields are private to this package. A Watcher is not safe to use
// from several goroutines at the same time.
type Watcher struct {
	client Client
	token  common.Address
	next   uint64 // the cursor: first block not read yet
	read   bool   // true once at least one range was read
	minted *big.Int
	burned *big.Int
}

// NewWatcher returns a Watcher that starts reading at startBlock.
// Go has no __init__: a function named New... plays that role.
func NewWatcher(client Client, token common.Address, startBlock uint64) *Watcher {
	return &Watcher{
		client: client,
		token:  token,
		next:   startBlock,
		minted: new(big.Int), // new(big.Int) is the number 0
		burned: new(big.Int),
	}
}

// Sync reads every block from the cursor to the current head, then asks the
// contract for totalSupply() at that same head.
func (w *Watcher) Sync(ctx context.Context) (Supply, error) {
	// Ask once: everything below refers to this one block.
	head, err := w.client.BlockNumber(ctx)
	if err != nil {
		// %w keeps the original error inside, like "raise ... from err".
		return Supply{}, fmt.Errorf("block number: %w", err)
	}
	// w.next-1 is the last block read. It only exists once w.read is true.
	if w.read && head < w.next-1 {
		return Supply{}, fmt.Errorf("head %d, last read %d: %w", head, w.next-1, ErrChainWentBack)
	}

	// Go's only loop keyword is "for". This one is a Python "while".
	for w.next <= head {
		from := w.next
		to := min(head, from+maxBlocks-1) // both ends are included

		// A topic filter is a list per position; an empty position matches
		// anything. Mint: from == zero. Burn: to == zero.
		// common.Hash{} is 32 zero bytes, which is the zero address as a topic.
		minted, err := w.sum(ctx, from, to, [][]common.Hash{{transferTopic}, {common.Hash{}}})
		if err != nil {
			return Supply{}, fmt.Errorf("mints in blocks %d-%d: %w", from, to, err)
		}
		burned, err := w.sum(ctx, from, to, [][]common.Hash{{transferTopic}, {}, {common.Hash{}}})
		if err != nil {
			return Supply{}, fmt.Errorf("burns in blocks %d-%d: %w", from, to, err)
		}

		// Only now, with both answers in hand, change the Watcher. If either
		// call failed above, the next Sync reads this range again.
		w.minted.Add(w.minted, minted) // big.Int: Add stores the result in w.minted
		w.burned.Add(w.burned, burned)
		w.next = to + 1
		w.read = true
	}

	out, err := w.client.CallContract(ctx,
		ethereum.CallMsg{To: &w.token, Data: totalSupplySelector},
		new(big.Int).SetUint64(head))
	if err != nil {
		return Supply{}, fmt.Errorf("totalSupply at block %d: %w", head, err)
	}
	// An address with no code answers with 0 bytes, not with an error.
	if len(out) != 32 {
		return Supply{}, fmt.Errorf("totalSupply returned %d bytes: %w", len(out), ErrNoContract)
	}

	return Supply{
		Block: head,
		// Copies: returning w.minted itself would share the number (like two
		// Python names for one list), and the next Sync would change it.
		Minted: new(big.Int).Set(w.minted),
		Burned: new(big.Int).Set(w.burned),
		Total:  new(big.Int).SetBytes(out),
	}, nil
}

// sum makes one FilterLogs call and adds up the amounts in the matching logs.
func (w *Watcher) sum(ctx context.Context, from, to uint64, topics [][]common.Hash) (*big.Int, error) {
	logs, err := w.client.FilterLogs(ctx, ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(from),
		ToBlock:   new(big.Int).SetUint64(to),
		Addresses: []common.Address{w.token},
		Topics:    topics,
	})
	if err != nil {
		return nil, fmt.Errorf("filter logs: %w", err)
	}

	total := new(big.Int)
	for _, l := range logs { // like "for l in logs"; _ throws away the index
		// The amount is not indexed, so it is in Data as one 32-byte number.
		if len(l.Data) != 32 {
			return nil, fmt.Errorf("transfer log in block %d: data is %d bytes, want 32", l.BlockNumber, len(l.Data))
		}
		total.Add(total, new(big.Int).SetBytes(l.Data))
	}
	return total, nil
}
