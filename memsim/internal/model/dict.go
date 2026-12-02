package model

// dict.c / dict.h (Redis 7.2).
//
// Every dict carries two hash tables so incremental rehash can be in flight.
// Stable state: table 0 allocated, table 1 NULL. Bucket count is a power of
// two, minimum DICT_HT_INITIAL_EXP => 4 buckets. Growth picks the smallest
// power of two with used/size <= 1 (dictExpand uses used*2 as the hint,
// _dictNextExp). The table is one contiguous array of dictEntry pointers.
const dictMinExp = 2 // 1<<2 = 4 initial buckets

// dictNextExp returns the bucket-array exponent for a dict holding n entries.
func dictNextExp(n int) int {
	if n <= 4 {
		return dictMinExp
	}
	// Smallest e with (1<<e) >= n (load factor 1.0 on expansion).
	e := dictMinExp
	for (1 << e) < n {
		e++
	}
	return e
}

// DictTableUsable is the allocator-rounded bucket array for one hash table.
func DictTableUsable(exp int) int {
	if exp < 0 {
		return 0
	}
	return JemallocRound((1 << exp) * 8)
}

// DictMemory models the stable-state footprint of one dict:
// rounded dict struct + one bucket array + entries (entries are separately
// malloc'd, each rounded individually by jemalloc; the struct is 24 bytes so
// rounding is a no-op but kept for fidelity).
type DictBreakdown struct {
	StructBytes int
	TableBytes  int
	EntryBytes  int
	Total       int
}

func DictMemory(nEntries int) DictBreakdown {
	b := DictBreakdown{
		StructBytes: JemallocRound(SizeofDictStruct),
		EntryBytes:  nEntries * JemallocRound(SizeofDictEntry),
	}
	if nEntries > 0 {
		b.TableBytes = DictTableUsable(dictNextExp(nEntries))
	} else {
		// Empty dict created fresh still has no table until the first insert;
		// Redis creates the dict struct with NULL tables.
		b.TableBytes = 0
	}
	b.Total = b.StructBytes + b.TableBytes + b.EntryBytes
	return b
}
