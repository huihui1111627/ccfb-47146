// Package gen produces synthetic Redis keyspace exports that reproduce the
// failure modes described in the incident: profile hashes split into many
// small hashes, long-prefixed zset members, pure-integer sets, mixed TTL,
// and keys deliberately placed just over / just under the encoding lines.
package gen

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"time"
)

// KeyJSON is the on-disk sampled-export schema. One line per key.
type KeyJSON struct {
	Key     string   `json:"key"`
	Type    string   `json:"type"`
	TTLms   int64    `json:"ttl_ms,omitempty"`
	Count   int      `json:"count"`
	Fields  []string `json:"fields,omitempty"`
	Values  []string `json:"values,omitempty"`
	Members []string `json:"members,omitempty"`
	Scores  []string `json:"scores,omitempty"`
}

// Options controls a generation run.
type Options struct {
	Seed        uint64
	TotalKeys   int
	SampleRate  float64 // fraction of keys written to the sample export
	ProfileHash float64 // fraction of keys that are profile small-hashes
	ZsetPrefix  float64 // fraction that are long-prefix zsets
	IntSet      float64 // fraction that are pure-integer sets
	ListMix     float64 // fraction that are quicklist lists
	StringMix   float64 // fraction that are plain strings
	// BoundaryBias fraction of keys engineered to sit within +/-10% of an
	// encoding threshold (just-over / just-under the line).
	BoundaryBias float64
}

// DefaultOptions matches the incident workload shape.
func DefaultOptions() Options {
	return Options{
		Seed:         20261203,
		TotalKeys:    10_000_000,
		SampleRate:   0.02,
		ProfileHash:  0.42,
		ZsetPrefix:   0.25,
		IntSet:       0.15,
		ListMix:      0.08,
		StringMix:    0.10,
		BoundaryBias: 0.20,
	}
}

// Stats summarizes what was generated (full population, not just the sample).
type Stats struct {
	TotalKeys    int
	SampledKeys  int
	ByType       map[string]int
	TTLKeys      int
	BoundaryKeys int
}

// Generator streams generated keys to w (JSONL), while also emitting every
// key to fullSink when non-nil (the simulator wants the complete 10M set
// without holding it in memory).
type Generator struct {
	rng      *rand.Rand
	opts     Options
	w        *bufio.Writer
	fullSink io.Writer
	fullBuf  *bufio.Writer
	enc      *json.Encoder
	fullEnc  *json.Encoder
	stats    Stats
}

// NewGenerator builds a generator. fullSink may be nil.
func NewGenerator(w io.Writer, fullSink io.Writer, opts Options) *Generator {
	g := &Generator{
		rng:      rand.New(rand.NewPCG(opts.Seed, opts.Seed^0x9e3779b97f4a7c15)),
		opts:     opts,
		w:        bufio.NewWriterSize(w, 1<<20),
		fullSink: fullSink,
		stats:    Stats{ByType: map[string]int{}},
	}
	g.enc = json.NewEncoder(g.w)
	if fullSink != nil {
		g.fullBuf = bufio.NewWriterSize(fullSink, 1<<20)
		g.fullEnc = json.NewEncoder(g.fullBuf)
	}
	return g
}

const longPrefix = "user_profile_v2_segment_geo_region_channel_device_campaign::"

// Run emits TotalKeys keys.
func (g *Generator) Run() (Stats, error) {
	o := g.opts
	for i := 0; i < o.TotalKeys; i++ {
		k, err := g.makeKey(i)
		if err != nil {
			return g.stats, err
		}
		g.stats.ByType[k.Type]++
		if k.TTLms > 0 {
			g.stats.TTLKeys++
		}
		if g.fullEnc != nil {
			if err := g.fullEnc.Encode(k); err != nil {
				return g.stats, err
			}
		}
		// Deterministic sampling so reruns agree.
		if g.rng.Float64() < o.SampleRate {
			if err := g.enc.Encode(k); err != nil {
				return g.stats, err
			}
			g.stats.SampledKeys++
		}
		if i%(1_000_000) == 0 && i > 0 {
			_ = g.w.Flush()
		}
	}
	if err := g.w.Flush(); err != nil {
		return g.stats, err
	}
	if g.fullBuf != nil {
		if err := g.fullBuf.Flush(); err != nil {
			return g.stats, err
		}
	}
	g.stats.TotalKeys = o.TotalKeys
	return g.stats, nil
}

func (g *Generator) ttl() time.Duration {
	// ~60% of keys carry a TTL, spread from 10 minutes to 30 days.
	if g.rng.Float64() > 0.6 {
		return 0
	}
	return time.Duration(10+g.rng.IntN(43190)) * time.Minute
}

func (g *Generator) makeKey(idx int) (KeyJSON, error) {
	r := g.rng.Float64()
	o := g.opts
	boundary := g.rng.Float64() < o.BoundaryBias
	switch {
	case r < o.ProfileHash:
		return g.makeProfileHash(idx, boundary), nil
	case r < o.ProfileHash+o.ZsetPrefix:
		return g.makePrefixZSet(idx, boundary), nil
	case r < o.ProfileHash+o.ZsetPrefix+o.IntSet:
		return g.makeIntSet(idx, boundary), nil
	case r < o.ProfileHash+o.ZsetPrefix+o.IntSet+o.ListMix:
		return g.makeList(idx), nil
	default:
		return g.makeString(idx), nil
	}
}

// makeProfileHash: many small hashes (the split-out profile shards), with a
// boundary subset clustered around 512 fields and 64-byte values.
func (g *Generator) makeProfileHash(idx int, boundary bool) KeyJSON {
	var n int
	switch {
	case boundary && g.rng.Float64() < 0.5:
		// straddle the 512-entry line
		if g.rng.Float64() < 0.5 {
			n = 505 + g.rng.IntN(15) // under
		} else {
			n = 513 + g.rng.IntN(20) // over
		}
	case boundary:
		n = 20 + g.rng.IntN(200)
	default:
		// The split profile: deliberately small shards.
		n = 8 + g.rng.IntN(90)
	}
	k := KeyJSON{
		Key:    fmt.Sprintf("prof:u%010d:shard%02d", idx, g.rng.IntN(16)),
		Type:   "hash",
		TTLms:  g.ttl().Milliseconds(),
		Count:  n,
		Fields: make([]string, n),
		Values: make([]string, n),
	}
	longValue := boundary && g.rng.Float64() < 0.35
	for i := 0; i < n; i++ {
		k.Fields[i] = fmt.Sprintf("f%04d", i)
		vlen := 12 + g.rng.IntN(24)
		if longValue {
			// push a subset of values across the 64-byte line
			if i == n/2 {
				vlen = 65 + g.rng.IntN(40)
			}
		}
		k.Values[i] = randToken(g.rng, vlen)
	}
	return k
}

// makePrefixZSet: members carrying a long shared prefix; boundary sets sit
// around the 128-member / 64-byte member lines.
func (g *Generator) makePrefixZSet(idx int, boundary bool) KeyJSON {
	var n int
	if boundary && g.rng.Float64() < 0.5 {
		if g.rng.Float64() < 0.5 {
			n = 120 + g.rng.IntN(8)
		} else {
			n = 129 + g.rng.IntN(20)
		}
	} else {
		n = 30 + g.rng.IntN(400)
	}
	k := KeyJSON{
		Key:    fmt.Sprintf("rank:biz%06d:%08d", g.rng.IntN(5000), idx),
		Type:   "zset",
		TTLms:  g.ttl().Milliseconds(),
		Count:  n,
		Fields: make([]string, n),
		Scores: make([]string, n),
	}
	useLongPrefix := g.rng.Float64() < 0.8
	for i := 0; i < n; i++ {
		if useLongPrefix {
			k.Fields[i] = longPrefix + fmt.Sprintf("m%06d", i)
		} else {
			k.Fields[i] = fmt.Sprintf("m%08d", i)
		}
		k.Scores[i] = fmt.Sprintf("%d.%02d", g.rng.IntN(1_000_000), g.rng.IntN(100))
	}
	return k
}

// makeIntSet: pure numeric members; boundary sets cluster around the 512
// intset line and a few widen to int32/int64 values.
func (g *Generator) makeIntSet(idx int, boundary bool) KeyJSON {
	var n int
	if boundary {
		if g.rng.Float64() < 0.5 {
			n = 490 + g.rng.IntN(22)
		} else {
			n = 513 + g.rng.IntN(40)
		}
	} else {
		n = 20 + g.rng.IntN(800)
	}
	k := KeyJSON{
		Key:     fmt.Sprintf("tag:set:%010d", idx),
		Type:    "set",
		TTLms:   g.ttl().Milliseconds(),
		Count:   n,
		Members: make([]string, n),
	}
	width := g.rng.Float64()
	for i := 0; i < n; i++ {
		var v int64
		switch {
		case width < 0.7:
			v = int64(g.rng.IntN(60000)) - 30000 // int16 range
		case width < 0.95:
			v = int64(g.rng.Uint32()) // int32 range
		default:
			v = int64(g.rng.Uint64()) // int64 range
		}
		k.Members[i] = fmt.Sprintf("%d", v)
	}
	return k
}

// makeList: quicklist lists; a boundary subset is sized so the entries cross
// the 8 KiB-per-node packing line and need multiple quicklist nodes.
func (g *Generator) makeList(idx int) KeyJSON {
	n := 50 + g.rng.IntN(900)
	k := KeyJSON{
		Key:     fmt.Sprintf("lst:q%010d", idx),
		Type:    "list",
		TTLms:   g.ttl().Milliseconds(),
		Count:   n,
		Members: make([]string, n),
	}
	entryLen := 16 + g.rng.IntN(200)
	for i := 0; i < n; i++ {
		k.Members[i] = randToken(g.rng, entryLen)
	}
	return k
}

func (g *Generator) makeString(idx int) KeyJSON {
	n := 8 + g.rng.IntN(120)
	// ~1 in 8 strings is a canonical integer (exercises int/shared encoding).
	var v string
	if g.rng.Float64() < 0.125 {
		v = fmt.Sprintf("%d", g.rng.IntN(20000)-5000)
	} else {
		v = randToken(g.rng, n)
	}
	return KeyJSON{
		Key:     fmt.Sprintf("str:k%010d", idx),
		Type:    "string",
		TTLms:   g.ttl().Milliseconds(),
		Count:   1,
		Members: []string{v},
	}
}

// randToken builds an alphanumeric token of exactly n bytes.
func randToken(rng *rand.Rand, n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[rng.IntN(len(alphabet))]
	}
	return string(b)
}
