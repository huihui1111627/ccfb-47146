package gen

import (
	"bytes"
	"strings"
	"testing"
)

func TestGeneratorDeterministicAndShaped(t *testing.T) {
	opts := Options{
		Seed: 7, TotalKeys: 20000, SampleRate: 0.5,
		ProfileHash: 0.42, ZsetPrefix: 0.25, IntSet: 0.15,
		ListMix: 0.08, StringMix: 0.10, BoundaryBias: 0.2,
	}
	var a, b bytes.Buffer
	g1 := NewGenerator(&a, nil, opts)
	st1, err := g1.Run()
	if err != nil {
		t.Fatal(err)
	}
	g2 := NewGenerator(&b, nil, opts)
	st2, err := g2.Run()
	if err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() {
		t.Fatal("same seed must produce identical output")
	}
	if st1.TotalKeys != 20000 || st2.SampledKeys != st1.SampledKeys {
		t.Fatalf("stats mismatch: %+v %+v", st1, st2)
	}
	// every required type is represented
	for _, want := range []string{"hash", "zset", "set", "list", "string"} {
		if st1.ByType[want] == 0 {
			t.Errorf("type %s not generated", want)
		}
	}
	if st1.TTLKeys == 0 {
		t.Error("expected some TTL keys")
	}
	// the long-prefix incident signature must appear
	if !strings.Contains(a.String(), longPrefix) {
		t.Error("long zset member prefix missing")
	}
}

func TestSampleRateBounds(t *testing.T) {
	opts := Options{
		Seed: 1, TotalKeys: 10000, SampleRate: 1.0,
		ProfileHash: 1, BoundaryBias: 0,
	}
	var s, f bytes.Buffer
	st, err := NewGenerator(&s, &f, opts).Run()
	if err != nil {
		t.Fatal(err)
	}
	if st.SampledKeys != st.TotalKeys {
		t.Errorf("rate=1.0 should sample all, got %d/%d", st.SampledKeys, st.TotalKeys)
	}
	// full sink gets every key even though the sample is a subset
	if lines := bytes.Count(f.Bytes(), []byte("\n")); lines != 10000 {
		t.Errorf("full sink lines = %d, want 10000", lines)
	}
}
