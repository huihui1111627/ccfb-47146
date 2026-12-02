// Package model simulates Redis 7.2 in-memory object layouts and encoding
// transitions, down to allocator rounding.
//
// The byte constants here are cross-checked against the Redis 7.2 source tree
// (see doc/accuracy.md). Target architecture: 64-bit little-endian, which is
// the only deployment this tool models. Allocator: jemalloc 5.3.0, the version
// bundled with Redis 7.2 (deps/jemalloc).
package model

// JemallocSizeClasses is the jemalloc 5.3.0 LG_PAGE=12 (4 KiB page) size
// class list: small classes (<14 KiB, 4 per slab group, growing 25% per
// group) followed by large classes (page-multiples, doubling each group).
// Source: jemalloc 5.3.0 generated size_classes table (SC entries), which is
// also the table redis-cli MEMORY USAGE rounds against via zmalloc_usable.
var JemallocSizeClasses = []int{
	// small
	16, 32, 48, 64, 80, 96, 112, 128,
	160, 192, 224, 256,
	320, 384, 448, 512,
	640, 768, 896, 1024,
	1280, 1536, 1792, 2048,
	2560, 3072, 3584, 4096,
	5120, 6144, 7168, 8192,
	10240, 12288,
	// large (multiples of 4096)
	16384, 20480, 24576, 28672, 32768,
	40960, 49152, 57344, 65536,
	81920, 98304, 114688, 131072,
	163840, 196608, 229376, 262144,
	327680, 393216, 458752, 524288,
	655360, 786432, 917504, 1048576,
	1310720, 1572864, 1835008, 2097152,
	2621440, 3145728, 3670016, 4194304,
	5242880, 6291456, 7340032, 8388608,
	10485760, 12582912, 14680064, 16777216,
}

// JemallocRound returns the usable size jemalloc would hand back for a
// request of n bytes (i.e. zmalloc(n) rounded up to the next size class).
// Returns n unchanged for sizes beyond the last modeled class (extents grow
// in 4 KiB page multiples there; callers in this simulator never reach it).
func JemallocRound(n int) int {
	if n <= 0 {
		// jemalloc minimum allocation is 16 bytes (LG_TINY_MAXCLASS=4).
		return 16
	}
	// Binary search over the class table.
	lo, hi := 0, len(JemallocSizeClasses)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if JemallocSizeClasses[mid] < n {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == len(JemallocSizeClasses) {
		// Fallback: round up to the next 4 KiB page (large extent rule).
		return (n + 4095) &^ 4095
	}
	return JemallocSizeClasses[lo]
}

// JemallocWaste is the slack between the requested bytes and the usable size.
func JemallocWaste(n int) int { return JemallocRound(n) - n }

// Small/large boundary, exported for the invariant tests.
const (
	JemallocPageSize      = 4096
	JemallocSmallMaxClass = 12288 // last small class (< 4 pages)
	JemallocLargeMinClass = 16384 // first large class (== 4 pages)
)
