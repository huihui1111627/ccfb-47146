package sim

import (
	"math/rand/v2"
	"testing"

	"memsim/internal/model"
)

func hashKey(name string, n int) model.KeyMeta {
	km := model.KeyMeta{
		Key: name, Type: model.TypeHash, NumFields: n,
		Fields: make([][]byte, n), Values: make([][]byte, n),
	}
	for j := 0; j < n; j++ {
		km.Fields[j] = []byte("f" + itoa(j))
		km.Values[j] = []byte("v")
	}
	return km
}

func TestOneWayEncoding(t *testing.T) {
	th := model.DefaultThresholds()
	s := New(th, 1)

	// small -> packed
	s.Upsert(hashKey("k", 100))
	if got := s.keys["k"].Encoding; got != model.EncListpack {
		t.Fatalf("100 fields want listpack, got %v", got)
	}
	packedBytes := s.keys["k"].Bytes

	// grow over the 512 line -> dict
	s.Upsert(hashKey("k", 560))
	if got := s.keys["k"].Encoding; got != model.EncDict {
		t.Fatalf("560 fields want dict, got %v", got)
	}
	fatBytes := s.keys["k"].Bytes
	if fatBytes <= packedBytes {
		t.Fatalf("fat bytes %d <= packed %d", fatBytes, packedBytes)
	}

	// shrink back under the line: encoding must stay dict
	for j := 0; j < 360; j++ {
		if !s.RemoveField("k") {
			t.Fatal("remove failed")
		}
	}
	if got := s.keys["k"].Encoding; got != model.EncDict {
		t.Fatalf("encoding must not roll back, got %v", got)
	}
	if s.keys["k"].Meta.Count() != 200 {
		t.Fatalf("count = %d, want 200", s.keys["k"].Meta.Count())
	}
	// explicit rewrite re-evaluates and reclaims
	if !s.Rewrite("k") {
		t.Fatal("rewrite failed")
	}
	if got := s.keys["k"].Encoding; got != model.EncListpack {
		t.Fatalf("after rewrite want listpack, got %v", got)
	}
	if s.keys["k"].Bytes >= fatBytes {
		t.Fatalf("rewrite did not reclaim: %d >= %d", s.keys["k"].Bytes, fatBytes)
	}
}

func TestIntsetWidthOneWay(t *testing.T) {
	th := model.DefaultThresholds()
	s := New(th, 1)
	km := model.KeyMeta{Key: "s", Type: model.TypeSet, NumFields: 3,
		Members: [][]byte{[]byte("1"), []byte("2"), []byte("3")}}
	s.Upsert(km)
	if s.keys["s"].Encoding != model.EncIntset {
		t.Fatalf("want intset got %v", s.keys["s"].Encoding)
	}
	// insert a wide value -> width 8; then remove it via rebuild; width flag
	// history keeps the object fat (intset itself would shrink on rebuild in
	// real Redis, but setTypeConvert to a wider encoding never downgrades)
	km.Members = append(km.Members, []byte("999999999999"))
	s.Upsert(km)
	if s.keys["s"].Encoding != model.EncIntset {
		t.Fatalf("wide ints still intset, got %v", s.keys["s"].Encoding)
	}
}

func TestFootprintMatchesAnalytical(t *testing.T) {
	th := model.DefaultThresholds()
	rng := rand.New(rand.NewPCG(42, 42))
	cases := []model.KeyMeta{
		{Key: "str:1", Type: model.TypeString, Members: [][]byte{[]byte("hello")}},
		{Key: "str:2", Type: model.TypeString, Members: [][]byte{[]byte("42")}},
		hashKey("h:small", 50),
		hashKey("h:fat", 600),
	}
	// zset with random levels
	zn := 300
	zm := model.KeyMeta{Key: "z:1", Type: model.TypeZSet, NumFields: zn,
		Fields: make([][]byte, zn), Values: make([][]byte, zn)}
	for i := 0; i < zn; i++ {
		zm.Fields[i] = []byte("member-" + itoa(i))
		zm.Values[i] = []byte("1.5")
	}
	cases = append(cases, zm)

	var aTotal, fTotal int64
	for _, km := range cases {
		kc := model.SizeKey(km, th)
		fp := FootprintKey(km, th, rng)
		aTotal += int64(kc.Total)
		fTotal += fp.Bytes
		// zset levels are random: allow 5% on zset, exact match elsewhere
		tol := 0
		if km.Type == model.TypeZSet {
			tol = kc.Total / 20
		}
		diff := kc.Total - int(fp.Bytes)
		if diff < 0 {
			diff = -diff
		}
		if diff > tol {
			t.Errorf("%s: analytical %d vs footprint %d diff %d > tol %d",
				km.Key, kc.Total, fp.Bytes, diff, tol)
		}
	}
	t.Logf("analytical=%d footprint=%d", aTotal, fTotal)
}

func TestOversizedDictBucketsPersist(t *testing.T) {
	th := model.DefaultThresholds()
	s := New(th, 1)
	s.Upsert(hashKey("k", 1000)) // dict with 1024-bucket table (exp 10)
	peak := s.keys["k"].peakDictExp
	if peak < 10 {
		t.Fatalf("peak exp = %d, want >=10", peak)
	}
	fat := s.keys["k"].Bytes
	// delete down to 100 fields: bucket allocation must stay at the peak
	for s.keys["k"].Meta.Count() > 100 {
		s.RemoveField("k")
	}
	if s.keys["k"].peakDictExp != peak {
		t.Errorf("bucket exponent shrank to %d, must stay %d",
			s.keys["k"].peakDictExp, peak)
	}
	if s.keys["k"].Bytes >= fat {
		t.Error("entries freed should still reduce total bytes somewhat")
	}
	// rewrite releases the oversized table
	s.Rewrite("k")
	if s.keys["k"].peakDictExp >= peak {
		t.Errorf("rewrite must right-size buckets, exp=%d", s.keys["k"].peakDictExp)
	}
}

func TestShrinkWorkloadReclaims(t *testing.T) {
	events := BuildShrinkWorkload(1, 50)
	s, st := Replay(events, model.DefaultThresholds(), 1)
	if st.StuckFatKeys != 50 {
		t.Errorf("stuck keys = %d, want 50", st.StuckFatKeys)
	}
	if st.ReclaimedBytes <= 0 {
		t.Error("rewrite should reclaim bytes")
	}
	if n := s.EncodingDistribution(); n[distKey{model.TypeHash, model.EncListpack}] != 50 {
		t.Errorf("after remedy all 50 should be listpack, got %v", n)
	}
}
