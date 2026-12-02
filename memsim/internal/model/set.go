package model

// Set sizing (t_set.c).
//
// Candidate encodings, checked in this order on each insert:
//
//	intset    : every member is a canonical integer AND
//	            count <= set-max-intset-entries.
//	listpack  : not an intset (or intset limit passed) while
//	            count <= set-max-listpack-entries AND every member length
//	            <= set-max-listpack-value.
//	dict (HT) : anything else. The set dict has no_value=1, so dictEntry
//	            carries only the key pointer (still 24 bytes, no payload).
//
// One-way behavior: an intset that admits one non-integer member converts to
// listpack; once listpack limits fail it converts to a dict. Deleting the
// offending members does not roll the encoding back.

// SizeSet computes the value-side footprint of a set key.
func SizeSet(members [][]byte, th Thresholds) KeyValueResult {
	th.fillDefaults()
	n := len(members)
	r := KeyValueResult{Type: TypeSet, Count: n}
	r.RobjBytes = JemallocRound(SizeofRobj)

	allInt := true
	values := make([]int64, 0, n)
	maxLen := 0
	for _, m := range members {
		if v, ok := tryParseInt(m); ok {
			values = append(values, v)
		} else {
			allInt = false
		}
		if len(m) > maxLen {
			maxLen = len(m)
		}
	}

	if allInt && n <= th.SetMaxIntsetEntries {
		r.Encoding = EncIntset
		w := IntsetWidthForValues(values)
		r.StructBytes = IntsetUsable(n, w)
		r.RawBytes = IntsetRawBytes(n, w)
		r.Total = r.RobjBytes + r.StructBytes
		return r
	}

	if n <= th.SetMaxListpackEntries && maxLen <= th.SetMaxListpackValue {
		r.Encoding = EncListpack
		if allInt {
			// Fell through intset only because of the count limit.
			r.ConvertReason = "intset-count"
		}
		r.StructBytes = LpUsable(members...)
		r.RawBytes = LpRawBytes(members...)
		r.Total = r.RobjBytes + r.StructBytes
		return r
	}

	r.Encoding = EncDict
	switch {
	case maxLen > th.SetMaxListpackValue:
		r.ConvertReason = "value"
	case n > th.SetMaxListpackEntries:
		r.ConvertReason = "entries"
	}
	d := DictMemory(n)
	r.StructBytes = d.StructBytes + d.TableBytes
	r.EntryBytes = d.EntryBytes
	// Set: one SDS per member. Integer members that land in a dict set are
	// stored as their text representation (setTypeAdd converts via sds).
	for _, m := range members {
		r.SdsBytes += SdsUsable(len(m))
	}
	r.RawBytes = SizeofDictStruct + DictTableRaw(n) + n*SizeofDictEntry
	r.Total = r.RobjBytes + r.StructBytes + r.EntryBytes + r.SdsBytes
	return r
}
