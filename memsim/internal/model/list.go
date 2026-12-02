package model

// List sizing (t_list.c / quicklist.c). Redis 7.2 lists are always a
// quicklist whose nodes hold listpacks. With the default
// list-max-listpack-size = -2 a node is full when adding the next element
// would push its listpack past 8 KiB (SIZE_SAFETY_LIMIT) or the element
// itself exceeds 8 KiB (then it gets a PLAIN node of its own).
//
// Charges: rounded quicklist struct (40B) + per node: rounded 32-byte
// quicklistNode + rounded listpack allocation. Entries inside a node share
// the listpack allocation.

const quicklistNodeByteLimit = 8192 // optimization_level for fill=-2

// ListNodeSpec describes one quicklist node: a PACKED listpack node (Raw is
// the unrounded listpack size) or a PLAIN node holding an oversized element
// (Plain=true, SdsLen is the element's SDS content length).
type ListNodeSpec struct {
	Plain  bool
	Raw    int // listpack request size (PACKED)
	SdsLen int // element content length (PLAIN)
}

// PlanListNodes runs the quicklist fill=-2 greedy packing: a node fills until
// the next element would cross 8 KiB, and an element whose own encoded size
// exceeds 8 KiB gets a PLAIN node to itself.
func PlanListNodes(entries [][]byte) []ListNodeSpec {
	var specs []ListNodeSpec
	cur := lpHeaderSize + lpEOFSize
	curCount := 0
	flush := func() {
		specs = append(specs, ListNodeSpec{Raw: cur})
		cur = lpHeaderSize + lpEOFSize
		curCount = 0
	}
	for _, e := range entries {
		es := LpEntrySize(e)
		if es > quicklistNodeByteLimit {
			if curCount > 0 {
				flush()
			}
			specs = append(specs, ListNodeSpec{Plain: true, SdsLen: len(e)})
			continue
		}
		if curCount > 0 && cur+es > quicklistNodeByteLimit {
			flush()
		}
		cur += es
		curCount++
	}
	if curCount > 0 {
		flush()
	}
	return specs
}

// SizeList computes the value-side footprint of a list key.
func SizeList(entries [][]byte, th Thresholds) KeyValueResult {
	th.fillDefaults()
	n := len(entries)
	r := KeyValueResult{Type: TypeList, Encoding: EncQuickList, Count: n}
	r.RobjBytes = JemallocRound(SizeofRobj)
	r.StructBytes = JemallocRound(SizeofQL)
	if n == 0 {
		// Empty list object does not really exist in Redis (deletes on last
		// pop), but keep the accounting well defined.
		r.Total = r.RobjBytes + r.StructBytes
		return r
	}
	for _, sp := range PlanListNodes(entries) {
		r.OtherBytes += JemallocRound(SizeofQLNode)
		if sp.Plain {
			r.OtherBytes += SdsUsable(sp.SdsLen)
		} else {
			r.OtherBytes += JemallocRound(sp.Raw)
			r.RawBytes += sp.Raw
		}
	}
	r.Total = r.RobjBytes + r.StructBytes + r.OtherBytes
	return r
}

// ListNodeCount returns how many quicklist nodes a list would occupy —
// useful for the operation-cost estimates in the analyzer.
func ListNodeCount(entries [][]byte) int {
	if len(entries) == 0 {
		return 0
	}
	return len(PlanListNodes(entries))
}
