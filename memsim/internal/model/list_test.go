package model

import "testing"

func TestQuicklistPlainNode(t *testing.T) {
	th := DefaultThresholds()
	// One normal element plus one element whose encoded size exceeds 8 KiB,
	// which Redis would place in a PLAIN quicklist node (raw SDS).
	big := make([]byte, 9000)
	for i := range big {
		big[i] = 'z'
	}
	entries := [][]byte{[]byte("small"), big}
	specs := PlanListNodes(entries)
	if len(specs) != 2 {
		t.Fatalf("node specs = %d, want 2", len(specs))
	}
	if !specs[1].Plain || specs[1].SdsLen != 9000 {
		t.Errorf("second node must be PLAIN with the 9000B element: %+v", specs[1])
	}
	r := SizeList(entries, th)
	if r.Total <= 0 {
		t.Fatal("zero-sized list")
	}
	// Two independent sizing paths must agree exactly for this shape.
	if got := ListNodeCount(entries); got != 2 {
		t.Errorf("node count = %d, want 2", got)
	}
}

func TestQuicklistPackingBoundary(t *testing.T) {
	th := DefaultThresholds()
	// ~500-byte elements: a node holds roughly 16 before crossing 8 KiB.
	entries := make([][]byte, 40)
	for i := range entries {
		entries[i] = make([]byte, 500)
	}
	specs := PlanListNodes(entries)
	if len(specs) < 2 {
		t.Fatalf("expected multiple packed nodes, got %d", len(specs))
	}
	for _, sp := range specs {
		if sp.Plain {
			t.Error("500B elements must stay PACKED")
		}
		if sp.Raw > 8192+64 { // allow a little for the element that crosses
			t.Errorf("packed node raw %d over the safety limit", sp.Raw)
		}
	}
	_ = SizeList(entries, th)
}
