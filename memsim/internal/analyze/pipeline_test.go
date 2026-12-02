package analyze

import (
	"bytes"
	"testing"

	"memsim/internal/gen"
	"memsim/internal/model"
)

// TestEndToEndPipeline drives generator -> analyzer on a small population and
// asserts every required artifact is produced, guarding the whole pipeline.
func TestEndToEndPipeline(t *testing.T) {
	opts := gen.Options{
		Seed: 99, TotalKeys: 5000, SampleRate: 0.1,
		ProfileHash: 0.4, ZsetPrefix: 0.25, IntSet: 0.15,
		ListMix: 0.1, StringMix: 0.1, BoundaryBias: 0.3,
	}
	var sample, full bytes.Buffer
	g := gen.NewGenerator(&sample, &full, opts)
	st, err := g.Run()
	if err != nil {
		t.Fatal(err)
	}
	if st.TotalKeys != 5000 || st.SampledKeys == 0 {
		t.Fatalf("bad stats: %+v", st)
	}

	var keys []model.KeyMeta
	if err := LoadJSONL(&sample, func(km model.KeyMeta) error {
		keys = append(keys, km)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(keys) != st.SampledKeys {
		t.Fatalf("loaded %d keys, want %d", len(keys), st.SampledKeys)
	}

	az := NewAnalyzer(model.DefaultThresholds(), 100)
	for _, km := range keys {
		az.Add(km)
	}
	rep := az.Finalize()
	if rep.SampleKeys != len(keys) || rep.TotalBytes <= rep.NaiveBytes {
		t.Fatalf("report sanity failed: %+v", rep)
	}
	// every value type present in the generator must appear in aggregates
	seen := map[model.ValueType]bool{}
	for _, a := range rep.ByAgg {
		seen[a.Type] = true
	}
	for _, want := range []model.ValueType{model.TypeString, model.TypeList,
		model.TypeHash, model.TypeSet, model.TypeZSet} {
		if !seen[want] {
			t.Errorf("type %s missing from aggregates", want)
		}
	}

	scenarios := ThresholdScan(keys, model.DefaultThresholds())
	if len(scenarios) == 0 {
		t.Error("no threshold scenarios produced")
	}
	plans := make([]SplitPlan, 0, 4)
	for _, sh := range []int{2, 4, 8} {
		plans = append(plans, EvaluateSplit(keys, sh, model.DefaultThresholds()))
	}
	for _, p := range plans {
		if p.OpCost <= 1.0 {
			t.Errorf("split %d has non-penalized op cost %f", p.Shards, p.OpCost)
		}
	}

	// the full stream must be independently loadable too
	n := 0
	if err := LoadJSONL(&full, func(km model.KeyMeta) error {
		n++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n != 5000 {
		t.Errorf("full stream count = %d, want 5000", n)
	}
}
