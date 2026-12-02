// Package sim runs a stateful, allocation-level simulation of a Redis key
// space. Unlike the analytical model (which sizes a key from its final shape),
// the simulator replays writes and deletes against mutable objects, so it
// reproduces history-dependent effects:
//
//   - encodings only upgrade (listpack->dict/skiplist, intset width growth)
//     and never roll back when members shrink back;
//   - SDS/listpack growth reallocs leave spare capacity until explicitly
//     rewritten (lpShrinkToFit / new object);
//   - dict resize is inhibited while rehash is paused, so bucket arrays can
//     stay oversized after deletes.
//
// Every allocation is counted through the same jemalloc rounding used by the
// analytical model, so the two totals can be compared directly.
package sim

import (
	"math/rand/v2"

	"memsim/internal/model"
)

// SimKey is one mutable key in the simulated keyspace.
type SimKey struct {
	Meta     model.KeyMeta
	Encoding model.Encoding
	// History flag: once a fat encoding is reached it stays for the object's
	// lifetime even if the content later fits a packed one again.
	Upgraded bool
	// Live allocations attributable to this key: block size -> count.
	Blocks map[int]int
	Bytes  int
	// container bookkeeping
	width       int // intset width
	peakDictExp int // largest bucket-array exponent ever allocated; Redis
	// dict tables do not shrink below the force-resize ratio while a
	// resize-avoid window is active, so deletes leave the bucket array big.
}

// Simulator owns the keyspace and a global allocation counter.
type Simulator struct {
	th       model.Thresholds
	rng      *rand.Rand
	keys     map[string]*SimKey
	ttlCount int
}

// New returns an empty simulator.
func New(th model.Thresholds, seed uint64) *Simulator {
	th.FillDefaults()
	return &Simulator{
		th:   th,
		rng:  rand.New(rand.NewPCG(seed, seed^0xdeadbeef)),
		keys: map[string]*SimKey{},
	}
}

func (s *Simulator) alloc(k *SimKey, raw int) int {
	usable := model.JemallocRound(raw)
	k.Blocks[usable]++
	k.Bytes += usable
	return usable
}

func (s *Simulator) free(k *SimKey, usable int) {
	k.Blocks[usable]--
	if k.Blocks[usable] == 0 {
		delete(k.Blocks, usable)
	}
	k.Bytes -= usable
}

// KeyCount returns the number of live keys.
func (s *Simulator) KeyCount() int { return len(s.keys) }

// Keys exposes live keys for verification/reporting.
func (s *Simulator) Keys() map[string]*SimKey { return s.keys }

// TTLCount returns how many live keys carry an expiration.
func (s *Simulator) TTLCount() int { return s.ttlCount }

// TotalBytes sums every live per-key allocation. Main-db bucket tables are
// global and added by callers via model.MainDBOverhead.
func (s *Simulator) TotalBytes() int64 {
	var n int64
	for _, k := range s.keys {
		n += int64(k.Bytes)
	}
	return n
}

// PerKeyBytes sums key-attributable allocations only (no global tables).
func (s *Simulator) PerKeyBytes() int64 {
	var n int64
	for _, k := range s.keys {
		n += int64(k.Bytes)
	}
	return n
}

// EncodingDistribution returns counts by (type, encoding) over live keys.
func (s *Simulator) EncodingDistribution() map[distKey]int {
	out := map[distKey]int{}
	for _, k := range s.keys {
		out[distKey{k.Meta.Type, k.Encoding}]++
	}
	return out
}

type distKey struct {
	t model.ValueType
	e model.Encoding
}
