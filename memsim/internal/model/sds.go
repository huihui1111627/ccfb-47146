package model

// SDS (sds.h / sds.c, Redis 7.2).
//
// Header sizes on 64-bit:
//   sdshdr5  = 1 byte  (flags; len packed in high 5 bits, no alloc field)
//   sdshdr8  = 3 bytes (len, alloc, flags)
//   sdshdr16 = 5 bytes
//   sdshdr32 = 9 bytes
//   sdshdr64 = 17 bytes
// Every SDS allocation is: header + content + 1 NUL terminator, then the
// whole request is rounded by the allocator. sdsReqType picks the smallest
// header whose length field fits (sds.c: sdsReqType), with strict "<"
// boundaries: type 5 holds [0,31], type 8 [32,255], type 16 [256,65535],
// type 32 [65536, 2^32-1].

const (
	sdsHdr5  = 1
	sdsHdr8  = 3
	sdsHdr16 = 5
	sdsHdr32 = 9
	sdsHdr64 = 17
	// SDS_MAX_PREALLOC, sds.h.
	sdsMaxPrealloc = 1024 * 1024
)

// sdsHeaderSize returns sdsHdrSize for the type sdsReqType would pick.
func sdsHeaderSize(contentLen int) int {
	switch {
	case contentLen < 1<<5:
		return sdsHdr5
	case contentLen < 1<<8:
		return sdsHdr8
	case contentLen < 1<<16:
		return sdsHdr16
	case contentLen < 1<<32:
		return sdsHdr32
	default:
		return sdsHdr64
	}
}

// SdsRawBytes is the exact malloc request for a *new* SDS holding contentLen
// bytes (sdsnewlen path: no spare room, NUL terminator included).
func SdsRawBytes(contentLen int) int {
	if contentLen == 0 {
		// sdsnewlen("") explicitly upgrades type 5 -> type 8 because empty
		// SDS are normally append targets.
		return sdsHdr8 + 0 + 1
	}
	return sdsHeaderSize(contentLen) + contentLen + 1
}

// SdsUsable rounds a fresh-SDS allocation through jemalloc.
func SdsUsable(contentLen int) int { return JemallocRound(SdsRawBytes(contentLen)) }

// SdsGrow models _sdsMakeRoomRequest: given current allocated content length
// and an append, return the new allocated content length after the growth
// policy (double while under 1 MiB, else +1 MiB). The type may widen when the
// new length crosses a header boundary.
func SdsGrow(curAlloc int, addLen int) int {
	newLen := curAlloc + addLen
	if newLen < sdsMaxPrealloc {
		newLen *= 2
	} else {
		newLen += sdsMaxPrealloc
	}
	return newLen
}

// SdsUsableAfterAppend models a realloc caused by appending to an existing SDS.
func SdsUsableAfterAppend(curAlloc int, addLen int) int {
	return JemallocRound(sdsHeaderSize(SdsGrow(curAlloc, addLen)) + SdsGrow(curAlloc, addLen) + 1)
}
