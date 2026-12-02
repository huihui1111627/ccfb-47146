package model

// MainDB models the two dictionaries every Redis logical database has:
// db->dict (key -> robj) and db->expires (key -> expire timestamp).
// Bucket arrays are global allocations not attributable to a single key, so
// they are accounted separately when extrapolating cluster totals.

// MainDBOverhead is the allocator-rounded bucket-array + dict-struct cost of
// the keyspace dictionaries for keyCount keys.
func MainDBOverhead(keyCount int, withTTLCount int) int {
	total := DictMemory(keyCount).StructBytes + DictMemory(keyCount).TableBytes
	if withTTLCount > 0 {
		e := DictMemory(withTTLCount)
		total += e.StructBytes + e.TableBytes
	}
	return total
}
