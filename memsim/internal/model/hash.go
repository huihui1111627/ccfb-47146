package model

// Hash sizing (t_hash.c).
//
// Listpack while BOTH hold (h_type = OBJ_HASH_LISTPACK):
//   - number of fields <= hash-max-listpack-entries
//   - every field name and value length <= hash-max-listpack-value
// Entries are stored as alternating field/value listpack elements.
// On violation the whole object converts to OBJ_ENCODING_HT (a dict of SDS ->
// SDS) and never converts back automatically.

// SizeHash computes the value-side footprint of a hash key.
func SizeHash(fields, values [][]byte, th Thresholds) KeyValueResult {
	th.fillDefaults()
	n := len(fields)
	r := KeyValueResult{Type: TypeHash, Count: n}
	// Defensive: a malformed export may carry fewer values than fields; treat
	// missing values as empty rather than indexing out of range.
	valueAt := func(i int) []byte {
		if i < len(values) {
			return values[i]
		}
		return nil
	}

	packed := n <= th.HashMaxListpackEntries
	overEntry := 0 // which entry (1-based) crosses the value threshold, 0 = none
	if packed {
		for i := 0; i < n; i++ {
			if len(fields[i]) > th.HashMaxListpackValue || len(valueAt(i)) > th.HashMaxListpackValue {
				packed = false
				overEntry = i + 1
				break
			}
		}
	}

	r.RobjBytes = JemallocRound(SizeofRobj)
	if packed {
		r.Encoding = EncListpack
		entries := make([][]byte, 0, 2*n)
		for i := 0; i < n; i++ {
			entries = append(entries, fields[i], valueAt(i))
		}
		r.StructBytes = LpUsable(entries...)
		r.RawBytes = LpRawBytes(entries...)
		r.Total = r.RobjBytes + r.StructBytes
		return r
	}

	r.Encoding = EncDict
	if n > th.HashMaxListpackEntries {
		r.ConvertReason = "entries" // count threshold exceeded
	} else {
		r.ConvertReason = "value" // a field/value exceeded the length threshold
		r.OverIndex = overEntry
	}
	d := DictMemory(n)
	r.StructBytes = d.StructBytes + d.TableBytes
	r.EntryBytes = d.EntryBytes
	// Each field name and each field value is a separately allocated SDS.
	for i := 0; i < n; i++ {
		r.SdsBytes += SdsUsable(len(fields[i])) + SdsUsable(len(valueAt(i)))
	}
	r.RawBytes = SizeofDictStruct + DictTableRaw(n) + n*SizeofDictEntry
	r.Total = r.RobjBytes + r.StructBytes + r.EntryBytes + r.SdsBytes
	return r
}

// DictTableRaw gives the unrounded bucket-array request, for RawBytes output.
func DictTableRaw(n int) int {
	if n == 0 {
		return 0
	}
	return (1 << dictNextExp(n)) * 8
}
