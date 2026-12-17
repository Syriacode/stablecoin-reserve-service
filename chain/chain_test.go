package chain

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

var (
	token = common.HexToAddress("0x1000000000000000000000000000000000000001")
	alice = common.HexToAddress("0x2000000000000000000000000000000000000002")
	bob   = common.HexToAddress("0x3000000000000000000000000000000000000003")
	zero  = common.Address{}
)

// fakeNode is an in-memory Client. It satisfies the interface just by having
// the three methods.
type fakeNode struct {
	head   uint64
	logs   []types.Log
	supply []byte // what totalSupply() answers

	failBurns int         // how many burn queries should still fail
	ranges    [][2]uint64 // block range of every mint query
	heads     int         // BlockNumber calls
	callBlock uint64      // block of the last CallContract
}

var errNode = errors.New("node is down")

func (f *fakeNode) BlockNumber(context.Context) (uint64, error) {
	f.heads++
	return f.head, nil
}

// FilterLogs filters by range, address and topics, as a real node does.
func (f *fakeNode) FilterLogs(_ context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	from, to := q.FromBlock.Uint64(), q.ToBlock.Uint64()
	if len(q.Topics) == 3 { // the burns query
		if f.failBurns > 0 {
			f.failBurns--
			return nil, errNode
		}
	} else {
		f.ranges = append(f.ranges, [2]uint64{from, to})
	}

	var out []types.Log
	for _, l := range f.logs {
		if l.BlockNumber < from || l.BlockNumber > to || !slices.Contains(q.Addresses, l.Address) {
			continue
		}
		match := true
		for i, want := range q.Topics {
			if len(want) > 0 && !slices.Contains(want, l.Topics[i]) {
				match = false
			}
		}
		if match {
			out = append(out, l)
		}
	}
	return out, nil
}

func (f *fakeNode) CallContract(_ context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error) {
	if *msg.To != token || !bytes.Equal(msg.Data, common.FromHex("0x18160ddd")) {
		return nil, errors.New("unexpected call")
	}
	f.callBlock = block.Uint64()
	return f.supply, nil
}

func word(n int64) []byte { return common.BigToHash(big.NewInt(n)).Bytes() }

// transfer builds a Transfer log. The topic is spelled out so that a typo in
// the signature in chain.go makes the tests fail.
func transfer(block uint64, from, to common.Address, amount int64) types.Log {
	return types.Log{
		Address:     token,
		BlockNumber: block,
		Topics: []common.Hash{
			common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"),
			common.BytesToHash(from.Bytes()),
			common.BytesToHash(to.Bytes()),
		},
		Data: word(amount),
	}
}

// check fails the test if the three amounts are not the expected ones.
func check(t *testing.T, s Supply, minted, burned, total int64) {
	t.Helper() // report failures at the caller's line
	if s.Minted.Cmp(big.NewInt(minted)) != 0 || s.Burned.Cmp(big.NewInt(burned)) != 0 || s.Total.Cmp(big.NewInt(total)) != 0 {
		t.Errorf("minted=%s burned=%s total=%s, want %d %d %d", s.Minted, s.Burned, s.Total, minted, burned, total)
	}
}

// mustSync runs one Sync and stops the test if it fails.
func mustSync(t *testing.T, w *Watcher) Supply {
	t.Helper()
	s, err := w.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return s
}

func TestSyncIgnoresNormalTransfers(t *testing.T) {
	other := transfer(3, zero, alice, 999) // a mint of some other token
	other.Address = bob
	node := &fakeNode{head: 10, supply: word(70), logs: []types.Log{
		transfer(1, zero, alice, 100),
		transfer(2, alice, bob, 55),
		transfer(3, alice, zero, 30),
		other,
	}}

	s := mustSync(t, NewWatcher(node, token, 0))

	check(t, s, 100, 30, 70)
	if s.Block != 10 || node.callBlock != 10 || node.heads != 1 {
		t.Errorf("Block=%d callBlock=%d BlockNumber calls=%d, want 10 10 1", s.Block, node.callBlock, node.heads)
	}
}

func TestTwoSyncsCountOnce(t *testing.T) {
	node := &fakeNode{head: 5, supply: word(100), logs: []types.Log{transfer(5, zero, alice, 100)}}
	w := NewWatcher(node, token, 0)

	first := mustSync(t, w)
	check(t, mustSync(t, w), 100, 0, 100) // same head: nothing new

	node.head = 6
	node.logs = append(node.logs, transfer(6, zero, bob, 1), transfer(6, alice, zero, 2))
	node.supply = word(99)
	check(t, mustSync(t, w), 101, 2, 99)

	check(t, first, 100, 0, 100) // an old Supply must not have changed
}

func TestBurnsErrorThenRetryCountsOnce(t *testing.T) {
	node := &fakeNode{head: 10, supply: word(70), failBurns: 1, logs: []types.Log{
		transfer(1, zero, alice, 100),
		transfer(2, alice, zero, 30),
	}}
	w := NewWatcher(node, token, 0)

	if _, err := w.Sync(context.Background()); !errors.Is(err, errNode) {
		t.Fatalf("err = %v, want errNode", err)
	}
	check(t, mustSync(t, w), 100, 30, 70)
}

func TestLongRangeIsSplit(t *testing.T) {
	// Blocks 100..2599 are 2,500 blocks. The logs sit on the range edges.
	node := &fakeNode{head: 2599, supply: word(15), logs: []types.Log{
		transfer(99, zero, alice, 1000), // before startBlock
		transfer(100, zero, alice, 1),
		transfer(1099, zero, alice, 2),
		transfer(1100, zero, alice, 4),
		transfer(2599, zero, alice, 8),
	}}

	check(t, mustSync(t, NewWatcher(node, token, 100)), 15, 0, 15)

	want := [][2]uint64{{100, 1099}, {1100, 2099}, {2100, 2599}}
	if !slices.Equal(node.ranges, want) {
		t.Errorf("ranges = %v, want %v", node.ranges, want)
	}
}

func TestNoContract(t *testing.T) {
	for _, out := range [][]byte{nil, make([]byte, 31), make([]byte, 64)} {
		w := NewWatcher(&fakeNode{head: 1, supply: out}, token, 0)
		if _, err := w.Sync(context.Background()); !errors.Is(err, ErrNoContract) {
			t.Errorf("%d bytes: err = %v, want ErrNoContract", len(out), err)
		}
	}
}

func TestChainWentBack(t *testing.T) {
	node := &fakeNode{head: 10, supply: word(0)}
	w := NewWatcher(node, token, 0)
	mustSync(t, w)

	node.head = 9
	if _, err := w.Sync(context.Background()); !errors.Is(err, ErrChainWentBack) {
		t.Errorf("err = %v, want ErrChainWentBack", err)
	}
}
