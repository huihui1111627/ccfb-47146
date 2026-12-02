package model

// intset.c (Redis 7.2). Layout:
//
//	uint32 encoding   (INTSET_ENC_INT16=2, INT32=4, INT64=8)
//	uint32 length     (number of members)
//	int<encoding> contents[length]
//
// Upgrades are one-way: when an inserted value exceeds the current width the
// whole set is rewritten at the next width. Downgrades never happen, even if
// the wide members are later deleted — matching the "encoding only grows"
// behavior the simulator must reproduce.
const intsetHeaderSize = 8

// IntsetEncodingWidth returns the contents element width needed for a value.
func IntsetEncodingWidth(v int64) int {
	switch {
	case v >= -32768 && v <= 32767:
		return 2
	case v >= -2147483648 && v <= 2147483647:
		return 4
	default:
		return 8
	}
}

// IntsetWidthForValues is the width the whole intset must use for the set.
func IntsetWidthForValues(values []int64) int {
	w := 2
	for _, v := range values {
		if wv := IntsetEncodingWidth(v); wv > w {
			w = wv
		}
	}
	return w
}

// IntsetRawBytes is the exact allocation request for an intset.
func IntsetRawBytes(n int, width int) int { return intsetHeaderSize + n*width }

// IntsetUsable rounds through the allocator.
func IntsetUsable(n int, width int) int {
	return JemallocRound(IntsetRawBytes(n, width))
}
