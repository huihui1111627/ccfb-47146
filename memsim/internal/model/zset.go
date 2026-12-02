package model

// ZSet sizing (t_zset.c).
//
// Listpack while BOTH hold (OBJ_ZSET_LISTPACK):
//   - member count <= zset-max-listpack-entries
//   - every member name length <= zset-max-listpack-value
// Elements are stored as alternating member(SDS text)/score(listpack float
// encoding) pairs. Scores use listpack integer encoding when the double is a
// whole number representable as int64, otherwise shortest-round-trip decimal
// text (up to 24 chars via snprintf %.17g).
//
// On violation zsetConvert builds a zset{dict, zskiplist}:
//   dict   : member SDS -> score stored as double *inside* the dictEntry
//            union (no separate score allocation), one 24-byte entry each.
//   zsl    : one zskiplistNode per member with a random level (geometric,
//            p=1/4, max 32), an SDS copy of the member, score, backward
//            pointer and level[] forward/span pairs. Plus a 32-byte header
//            node allocated once at level 32 (1+31 levels => 32+31*16).

// zsetRandomLevel mirrors zslRandomLevel using a deterministic stream so
// simulations are reproducible. maxlevel=32, p=0.25.
func zsetRandomLevel(rng RNG) int {
	level := 1
	for rng.Uint32()&0xFFFF < 0xFFFF/4 {
		level++
		if level == 32 {
			break
		}
	}
	return level
}

// RNG is the minimal random source the model needs (math/rand.Rand satisfies it).
type RNG interface {
	Uint32() uint32
}

// zslNodeSize: rounded allocation of one skiplist node at the given level,
// including its member SDS. Node body = 32 + (level-1)*16 (no flexible-array
// charge for level 1 beyond the struct base).
func zslNodeSize(level int, memberLen int) int {
	body := 32 + (level-1)*SizeofZslLevel
	return JemallocRound(body) + SdsUsable(memberLen)
}

// SizeZSet computes the value-side footprint of a sorted set.
func SizeZSet(members, scoreText [][]byte, th Thresholds) KeyValueResult {
	return sizeZSet(members, scoreText, th, nil)
}

func sizeZSet(members, scoreText [][]byte, th Thresholds, rng RNG) KeyValueResult {
	th.fillDefaults()
	n := len(members)
	r := KeyValueResult{Type: TypeZSet, Count: n}
	r.RobjBytes = JemallocRound(SizeofRobj)

	maxLen := 0
	for _, m := range members {
		if len(m) > maxLen {
			maxLen = len(m)
		}
	}
	if n <= th.ZsetMaxListpackEntries && maxLen <= th.ZsetMaxListpackValue {
		r.Encoding = EncListpack
		entries := make([][]byte, 0, 2*n)
		for i := 0; i < n; i++ {
			entries = append(entries, members[i], scoreText[i])
		}
		r.StructBytes = LpUsable(entries...)
		r.RawBytes = LpRawBytes(entries...)
		r.Total = r.RobjBytes + r.StructBytes
		return r
	}

	r.Encoding = EncSkipList
	if maxLen > th.ZsetMaxListpackValue {
		r.ConvertReason = "value"
	} else {
		r.ConvertReason = "entries"
	}
	// dict half
	d := DictMemory(n)
	r.StructBytes += JemallocRound(SizeofZsetStruct) + d.StructBytes + d.TableBytes
	r.EntryBytes += d.EntryBytes
	// skiplist half
	r.StructBytes += JemallocRound(SizeofZsl)
	r.OtherBytes += JemallocRound(SizeofZslHeader) // header node, always 32-level
	if rng == nil {
		// Analytical mode: expected node body under the level distribution.
		// P(level >= k) = 0.25^(k-1); the simulator clamps at 32, whose
		// missing tail is ~2^-62 and therefore irrelevant. E[level] = 4/3.
		expBody := 32.0 // base struct at level 1
		for k := 2; k <= 32; k++ {
			expBody += powQuarter(k-1) * float64(SizeofZslLevel)
		}
		r.OtherBytes += int(float64(n)*expBody + 0.5)
	} else {
		for i := 0; i < n; i++ {
			lvl := zsetRandomLevel(rng)
			r.OtherBytes += JemallocRound(32 + (lvl-1)*SizeofZslLevel)
		}
	}
	// Member SDS: one copy for the dict and a second copy for the zsl node
	// (zsetConvert dupalloc's each member twice).
	for _, m := range members {
		r.SdsBytes += 2 * SdsUsable(len(m))
	}
	r.RawBytes = SizeofZsetStruct + SizeofDictStruct + DictTableRaw(n) + n*SizeofDictEntry +
		SizeofZsl + SizeofZslHeader
	r.Total = r.RobjBytes + r.StructBytes + r.EntryBytes + r.SdsBytes + r.OtherBytes
	return r
}

// powQuarter returns 0.25^k without pulling in math (kept exact as doubles
// for the small k range used here).
func powQuarter(k int) float64 {
	p := 1.0
	for i := 0; i < k; i++ {
		p *= 0.25
	}
	return p
}
