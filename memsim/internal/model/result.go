package model

// KeyValueResult is the itemized, allocator-rounded memory accounting for one
// key's value object. Key-side cost (main db dict entry, key SDS, expire
// entry) is added by SizeKey, not included here.
type KeyValueResult struct {
	Type     ValueType
	Encoding Encoding
	Count    int

	// Itemized rounded allocations.
	RobjBytes   int // rounded robj (0 when the object is shared)
	StructBytes int // container: listpack/intset/dict struct+buckets/quicklist/zset struct
	EntryBytes  int // dictEntry or zskiplistNode allocations
	SdsBytes    int // per-member SDS allocations
	OtherBytes  int // misc: zsl header node, extra levels, ql nodes, ...

	// RawBytes is the un-rounded (pre-allocator) request size of the main
	// container body, used in accuracy reporting.
	RawBytes int

	// ConvertReason / OverIndex explain why a key is in a "fat" encoding.
	ConvertReason string
	OverIndex     int

	Total int
}

// KeyCost is the full per-key accounting returned to the analyzer.
type KeyCost struct {
	Meta        KeyMeta
	Value       KeyValueResult
	KeySDS      int // rounded SDS holding the key name
	ExpireEntry int // rounded dictEntry in db->expires, 0 without TTL
	Total       int // everything attributable to this key
	NaiveBytes  int // rough estimate: key length + sum of member/value lengths
}

// SizeKey assembles the full per-key footprint including the main-dict entry
// (shared 24-byte charge per key), the key-name SDS and optional TTL entry.
func SizeKey(m KeyMeta, th Thresholds) KeyCost {
	kc := KeyCost{Meta: m, KeySDS: SdsUsable(len(m.Key))}
	switch m.Type {
	case TypeString:
		sb := SizeStringValue(firstOrNil(m))
		kc.Value = KeyValueResult{
			Type: m.Type, Encoding: sb.Encoding, Count: 1,
			RobjBytes: sb.RobjBytes, StructBytes: sb.DataBytes,
			Total: sb.Total,
		}
	case TypeList:
		kc.Value = SizeList(m.Members, th)
	case TypeHash:
		kc.Value = SizeHash(m.Fields, m.Values, th)
	case TypeSet:
		kc.Value = SizeSet(m.Members, th)
	case TypeZSet:
		kc.Value = SizeZSet(m.Fields, m.Values, th)
	}
	if m.TTL > 0 {
		kc.ExpireEntry = JemallocRound(SizeofExpireEntry)
	}
	// Main db dict: exactly one 24-byte dictEntry per key (rounded 24->32).
	mainEntry := JemallocRound(SizeofDictEntry)
	kc.Total = mainEntry + kc.KeySDS + kc.ExpireEntry + kc.Value.Total

	// Naive estimate: key length + raw member/value text, nothing else.
	naive := len(m.Key)
	for _, b := range m.Members {
		naive += len(b)
	}
	for i := range m.Fields {
		naive += len(m.Fields[i])
		if i < len(m.Values) {
			naive += len(m.Values[i])
		}
	}
	kc.NaiveBytes = naive
	return kc
}

func firstOrNil(m KeyMeta) []byte {
	if len(m.Members) > 0 {
		return m.Members[0]
	}
	if len(m.Fields) > 0 {
		return m.Fields[0]
	}
	return nil
}
