package model

import "strconv"

// listpack.c (Redis 7.2). A listpack is:
//
//	byte 0..3 : uint32 total bytes
//	byte 4..5 : uint16 number of elements (saturates at 65535)
//	entries...
//	0xFF      : EOF marker
//
// Each entry = encoded element + back-length. Back-length is 1 byte when the
// entry is <= 127 bytes, otherwise 5 bytes (128..2^32-1). Integers parse with
// the strict string2ll rules: no leading zeroes except "0", optional '-'.
const (
	lpHeaderSize = 6
	lpEOFSize    = 1
	// Integer entry *payload* sizes (excluding backlen), from lpEncodeIntegerGetType.
	lpInt7Payload  = 1 // 0..127
	lpInt13Payload = 2 // -4096..4095
	lpInt16Payload = 3
	lpInt24Payload = 4
	lpInt32Payload = 5
	lpInt64Payload = 9
)

// tryParseInt mirrors lpStringToInt64: strict canonical integer text.
// Returns value,true only when the whole byte slice is a canonical int64.
func tryParseInt(b []byte) (int64, bool) {
	if len(b) == 0 || len(b) >= 21 { // LONG_STR_SIZE guard
		return 0, false
	}
	s := string(b)
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	// Reject leading zeroes / '+' / spaces that strconv would also reject,
	// plus "-0" which ParseInt accepts but string2ll rejects.
	if s == "-0" {
		return 0, false
	}
	if len(s) > 1 && (s[0] == '0' || (s[0] == '-' && s[1] == '0')) {
		return 0, false
	}
	return v, true
}

// lpIntPayloadSize maps an integer value to its encoded payload length.
func lpIntPayloadSize(v int64) int {
	switch {
	case v >= 0 && v <= 127:
		return lpInt7Payload
	case v >= -4096 && v <= 4095:
		return lpInt13Payload
	case v >= -32768 && v <= 32767:
		return lpInt16Payload
	case v >= -8388608 && v <= 8388607:
		return lpInt24Payload
	case v >= -2147483648 && v <= 2147483647:
		return lpInt32Payload
	default:
		return lpInt64Payload
	}
}

// lpBacklenSize returns the back-length field size for an entry whose total
// (marker+payload) size is entryPayload bytes.
func lpBacklenSize(entryPayload int) int {
	if entryPayload <= 127 {
		return 1
	}
	return 5
}

// LpEntrySize is the total on-disk size of one listpack entry including the
// length marker(s), payload and back-length byte(s).
func LpEntrySize(b []byte) int {
	if v, ok := tryParseInt(b); ok {
		p := lpIntPayloadSize(v)
		return p + lpBacklenSize(p)
	}
	n := len(b)
	var marker int
	switch {
	case n < 64:
		marker = 1 // 6-bit string
	case n < 4096:
		marker = 2 // 12-bit string
	default:
		marker = 5 // 32-bit string
	}
	p := marker + n
	return p + lpBacklenSize(p)
}

// LpRawBytes is the exact listpack byte count for a sequence of entries,
// including header and EOF.
func LpRawBytes(entries ...[]byte) int {
	n := lpHeaderSize + lpEOFSize
	for _, e := range entries {
		n += LpEntrySize(e)
	}
	return n
}

// LpUsable is the allocator-rounded listpack allocation.
func LpUsable(entries ...[]byte) int { return JemallocRound(LpRawBytes(entries...)) }

// TryParseInt is the exported strict integer check used by the analyzer.
func TryParseInt(b []byte) (int64, bool) { return tryParseInt(b) }

// LpAppendGrowth models listpack reallocation: lpPrealloc grows the buffer by
// roughly max(old, needed) — listpack doubles capacity while under 1 MB.
// Returns the new *usable* allocation after appending entries totaling addBytes.
func LpAppendGrowth(curUsable int, addBytes int) int {
	need := curUsable + addBytes
	if need < sdsMaxPrealloc {
		need *= 2
	} else {
		need += sdsMaxPrealloc
	}
	return JemallocRound(need)
}
