package model

// String value sizing (t_string.c / object.c).
//
// Three encodings:
//   int:    value parses as long long -> robj.ptr holds the integer directly.
//           Values 0..9999 additionally resolve to a *shared* object
//           (OBJ_SHARED_INTEGERS): only the main-dict entry is charged, the
//           robj itself is not per-key.
//   embstr: SDS payload <= 44. robj and SDS are one contiguous allocation:
//           round(16 + sdsRaw(len)). Single allocation, freed together.
//   raw:    payload > 44. Separate round(16) robj + rounded SDS allocation.

// StringValueBreakdown itemizes the value-side cost (excludes key and the
// main db dict entry, which are charged per-key elsewhere).
type StringValueBreakdown struct {
	Encoding  Encoding
	RobjBytes int // 0 for shared-integer objects
	DataBytes int // rounded SDS/data block (0 for int encoding)
	Total     int
	Shared    bool
}

// SizeStringValue computes the in-memory cost of a string-typed value.
func SizeStringValue(content []byte) StringValueBreakdown {
	b := StringValueBreakdown{}
	if v, ok := tryParseInt(content); ok {
		b.Encoding = EncInt
		if v >= 0 && v < SharedIntegers {
			// Shared object: no per-key robj allocation at all.
			b.Shared = true
			return b
		}
		b.RobjBytes = JemallocRound(SizeofRobj)
		b.Total = b.RobjBytes
		return b
	}
	raw := SdsRawBytes(len(content))
	if len(content) <= EmbstrSizeLimit {
		b.Encoding = EncEmbstr
		// Single block: robj followed immediately by the SDS.
		b.DataBytes = JemallocRound(SizeofRobj + raw)
		b.Total = b.DataBytes
		return b
	}
	b.Encoding = EncRaw
	b.RobjBytes = JemallocRound(SizeofRobj)
	b.DataBytes = SdsUsable(len(content))
	b.Total = b.RobjBytes + b.DataBytes
	return b
}
