package model

import "testing"

func TestEdgeCases(t *testing.T) {
	th := DefaultThresholds()

	// Empty string content: SDS type-8 allocation, embstr.
	k := KeyMeta{Key: "e", Type: TypeString, Members: [][]byte{[]byte("")}}
	kc := SizeKey(k, th)
	if kc.Value.Encoding != EncEmbstr {
		t.Errorf("empty string encoding = %v, want embstr", kc.Value.Encoding)
	}

	// A set beyond listpack entry limits must be a dict, regardless of the
	// listpack 16-bit numelements saturation (65535).
	n := 70000
	mems := make([][]byte, n)
	for i := range mems {
		mems[i] = []byte("x")
	}
	r := SizeSet(mems, th)
	if r.Encoding != EncDict {
		t.Errorf("70k set encoding = %v, want dict", r.Encoding)
	}
	if r.Total <= 0 {
		t.Error("70k set has zero cost")
	}

	// Hash with mismatched field/value lengths must not panic and must size.
	hk := KeyMeta{Key: "h", Type: TypeHash,
		Fields: [][]byte{[]byte("a"), []byte("b")}, Values: [][]byte{[]byte("1")}}
	_ = SizeKey(hk, th) // must not panic
}

func TestTTLCharge(t *testing.T) {
	th := DefaultThresholds()
	base := KeyMeta{Key: "ttl:k", Type: TypeHash,
		Fields: [][]byte{[]byte("f")}, Values: [][]byte{[]byte("v")}}
	without := SizeKey(base, th)
	withTTL := base
	withTTL.TTL = 1
	with := SizeKey(withTTL, th)
	if with.ExpireEntry != JemallocRound(SizeofExpireEntry) {
		t.Errorf("TTL entry = %d, want %d", with.ExpireEntry, JemallocRound(SizeofExpireEntry))
	}
	if with.Total-without.Total != with.ExpireEntry {
		t.Errorf("TTL delta = %d, want %d", with.Total-without.Total, with.ExpireEntry)
	}
}
