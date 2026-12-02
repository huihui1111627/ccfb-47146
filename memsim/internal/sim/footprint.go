package sim

import (
	"memsim/internal/model"
)

// KeyFootprint is the independent, block-by-block allocation accounting for
// one key. Unlike model.SizeKey (which computes sizes analytically from
// constants), this walks the same construction code the stateful simulator
// uses for live objects, but discards the key after counting. It is the
// second, independent implementation required by the acceptance check: if
// both paths agree within 2% across ten million keys, the layout constants
// are very likely right.
type KeyFootprint struct {
	Bytes       int64
	RawBytes    int64
	BlockCount  int64
	ByBlockSize map[int]int // rounded block size -> count (distribution check)
}

func newFootprint() KeyFootprint {
	return KeyFootprint{ByBlockSize: map[int]int{}}
}

func (f *KeyFootprint) charge(raw int) {
	usable := model.JemallocRound(raw)
	f.Bytes += int64(usable)
	f.RawBytes += int64(raw)
	f.BlockCount++
	f.ByBlockSize[usable]++
}

// FootprintKey builds one key value as fresh blocks and returns its total
// allocator-rounded cost including key SDS, main dict entry and TTL entry.
// rng drives skiplist levels; pass a deterministic rand for reproducibility.
func FootprintKey(km model.KeyMeta, th model.Thresholds, rng RNG) KeyFootprint {
	th.FillDefaults()
	f := newFootprint()
	b := newBlockBuilder(&f, rng)

	// key-side fixed charges
	b.charge(model.SizeofDictEntry)
	b.charge(model.SdsRawBytes(len(km.Key)))
	if km.TTL > 0 {
		b.charge(model.SizeofExpireEntry)
	}
	b.build(km, th)
	return f
}

// RNG is the randomness source for level draws. math/rand/v2.Rand satisfies it.
type RNG interface {
	Uint32() uint32
}

// blockBuilder funnels every allocation of one key through a Footprint.
type blockBuilder struct {
	fp  *KeyFootprint
	rng RNG
}

func newBlockBuilder(f *KeyFootprint, rng RNG) blockBuilder {
	return blockBuilder{fp: f, rng: rng}
}

func (b *blockBuilder) charge(raw int) { b.fp.charge(raw) }

func (b *blockBuilder) build(km model.KeyMeta, th model.Thresholds) {
	switch km.Type {
	case model.TypeString:
		b.buildString(km)
	case model.TypeList:
		b.buildList(km)
	case model.TypeHash:
		b.buildHash(km, th)
	case model.TypeSet:
		b.buildSet(km, th)
	case model.TypeZSet:
		b.buildZset(km, th)
	}
}

func (b *blockBuilder) buildString(km model.KeyMeta) {
	var content []byte
	if len(km.Members) > 0 {
		content = km.Members[0]
	}
	sb := model.SizeStringValue(content)
	if sb.Shared {
		return
	}
	if sb.Encoding == model.EncEmbstr {
		b.charge(sb.DataBytes) // charged as its rounded block size
		return
	}
	if sb.RobjBytes > 0 {
		b.charge(model.SizeofRobj)
	}
	if sb.DataBytes > 0 {
		b.charge(model.SdsRawBytes(len(content)))
	}
}

func (b *blockBuilder) buildList(km model.KeyMeta) {
	b.charge(model.SizeofRobj)
	b.charge(model.SizeofQL)
	for _, sp := range model.PlanListNodes(km.Members) {
		b.charge(model.SizeofQLNode)
		if sp.Plain {
			b.charge(model.SdsRawBytes(sp.SdsLen))
		} else {
			b.charge(sp.Raw)
		}
	}
}

func (b *blockBuilder) buildHash(km model.KeyMeta, th model.Thresholds) {
	n := len(km.Fields)
	r := model.SizeHash(km.Fields, km.Values, th)
	b.charge(model.SizeofRobj)
	if r.Encoding == model.EncListpack {
		entries := make([][]byte, 0, 2*n)
		for i := range km.Fields {
			entries = append(entries, km.Fields[i], km.Values[i])
		}
		b.charge(model.LpRawBytes(entries...))
		return
	}
	b.charge(model.SizeofDictStruct)
	if n > 0 {
		b.charge((1 << dictExp(n)) * 8)
	}
	for i := 0; i < n; i++ {
		b.charge(model.SizeofDictEntry)
		b.charge(model.SdsRawBytes(len(km.Fields[i])))
		b.charge(model.SdsRawBytes(len(km.Values[i])))
	}
}

func (b *blockBuilder) buildSet(km model.KeyMeta, th model.Thresholds) {
	n := len(km.Members)
	r := model.SizeSet(km.Members, th)
	b.charge(model.SizeofRobj)
	switch r.Encoding {
	case model.EncIntset:
		width := 2
		for _, m := range km.Members {
			if v, ok := model.TryParseInt(m); ok {
				if w := model.IntsetEncodingWidth(v); w > width {
					width = w
				}
			}
		}
		b.charge(model.IntsetRawBytes(n, width))
	case model.EncListpack:
		b.charge(model.LpRawBytes(km.Members...))
	default:
		b.charge(model.SizeofDictStruct)
		if n > 0 {
			b.charge((1 << dictExp(n)) * 8)
		}
		for _, m := range km.Members {
			b.charge(model.SizeofDictEntry)
			b.charge(model.SdsRawBytes(len(m)))
		}
	}
}

func (b *blockBuilder) buildZset(km model.KeyMeta, th model.Thresholds) {
	n := len(km.Fields)
	r := model.SizeZSet(km.Fields, km.Values, th)
	b.charge(model.SizeofRobj)
	if r.Encoding == model.EncListpack {
		entries := make([][]byte, 0, 2*n)
		for i := range km.Fields {
			entries = append(entries, km.Fields[i], km.Values[i])
		}
		b.charge(model.LpRawBytes(entries...))
		return
	}
	b.charge(model.SizeofZsetStruct)
	b.charge(model.SizeofDictStruct)
	if n > 0 {
		b.charge((1 << dictExp(n)) * 8)
	}
	b.charge(model.SizeofZsl)
	b.charge(model.SizeofZslHeader)
	for i := 0; i < n; i++ {
		b.charge(model.SizeofDictEntry)
		b.charge(model.SdsRawBytes(len(km.Fields[i])))
		lvl := zslLevel(b.rng)
		b.charge(32 + (lvl-1)*16)
		b.charge(model.SdsRawBytes(len(km.Fields[i])))
	}
}

func dictExp(n int) int {
	e := 2
	for (1 << e) < n {
		e++
	}
	return e
}

func zslLevel(rng RNG) int {
	level := 1
	for rng.Uint32()&0xFFFF < 0xFFFF/4 {
		level++
		if level == 32 {
			break
		}
	}
	return level
}
