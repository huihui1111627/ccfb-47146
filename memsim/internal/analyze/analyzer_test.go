package analyze

import (
	"testing"

	"memsim/internal/model"
)

func makeBytes(n int, ch byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = ch
	}
	return b
}

func TestBoundaryClassification(t *testing.T) {
	th := model.DefaultThresholds()
	az := NewAnalyzer(th, 100)

	// just over the 512 hash line
	over := model.KeyMeta{Key: "h1", Type: model.TypeHash, NumFields: 515,
		Fields: make([][]byte, 515), Values: make([][]byte, 515)}
	for i := range over.Fields {
		over.Fields[i] = []byte("f")
		over.Values[i] = []byte("v")
	}
	// just under the line (within 10%)
	under := over
	under.Key = "h2"
	under.Fields = under.Fields[:480]
	under.Values = under.Values[:480]
	under.NumFields = 480
	// far under, not boundary
	far := under
	far.Key = "h3"
	far.Fields = far.Fields[:20]
	far.Values = far.Values[:20]
	far.NumFields = 20

	az.Add(over)
	az.Add(under)
	az.Add(far)
	rep := az.Finalize()
	if len(rep.OverLines) != 1 {
		t.Errorf("over-line count = %d, want 1", len(rep.OverLines))
	}
	if len(rep.UnderNear) != 1 {
		t.Errorf("near-under count = %d, want 1", len(rep.UnderNear))
	}
	if rep.OverLines[0].Reason == "" {
		t.Error("over-line row missing reason")
	}
}

func TestValueLineBoundary(t *testing.T) {
	th := model.DefaultThresholds()
	az := NewAnalyzer(th, 100)
	km := model.KeyMeta{Key: "h", Type: model.TypeHash, NumFields: 10,
		Fields: make([][]byte, 10), Values: make([][]byte, 10)}
	for i := range km.Fields {
		km.Fields[i] = []byte("f")
		km.Values[i] = makeBytes(66, 'v') // over the 64 value line
	}
	az.Add(km)
	rep := az.Finalize()
	if len(rep.OverLines) != 1 || rep.OverLines[0].Reason == "" {
		t.Fatalf("value-line crossing not detected: %+v", rep.OverLines)
	}
}

func TestThresholdScanSavesBytes(t *testing.T) {
	th := model.DefaultThresholds()
	// 200 fat hashes just over the entries line.
	keys := make([]model.KeyMeta, 200)
	for i := range keys {
		km := model.KeyMeta{Key: "h" + itoa(i), Type: model.TypeHash, NumFields: 560,
			Fields: make([][]byte, 560), Values: make([][]byte, 560)}
		for j := range km.Fields {
			km.Fields[j] = []byte("f")
			km.Values[j] = []byte("v")
		}
		keys[i] = km
	}
	res := ThresholdScan(keys, th)
	best := res[0]
	for _, r := range res {
		if r.Saved > best.Saved {
			best = r
		}
	}
	if best.Saved <= 0 {
		t.Fatalf("threshold tuning should save bytes, best=%+v", best)
	}
}

func TestStreamingMatchesBounded(t *testing.T) {
	th := model.DefaultThresholds()
	keys := make([]model.KeyMeta, 0, 120)
	// mix: packed hash, fat hash, fat zset, intset set
	for i := 0; i < 40; i++ {
		keys = append(keys, hashKeyForTest("p"+itoa(i), 100))
	}
	for i := 0; i < 40; i++ {
		keys = append(keys, hashKeyForTest("f"+itoa(i), 600))
	}
	for i := 0; i < 40; i++ {
		km := model.KeyMeta{Key: "z" + itoa(i), Type: model.TypeZSet, NumFields: 200,
			Fields: make([][]byte, 200), Values: make([][]byte, 200)}
		for j := range km.Fields {
			km.Fields[j] = makeBytes(70, 'm') // over the 64 value line
			km.Values[j] = []byte("1.5")
		}
		keys = append(keys, km)
	}

	want := ThresholdScan(keys, th)
	ev := NewStreamingEvaluator(th)
	for _, km := range keys {
		ev.Add(km)
	}
	got := ev.Scenarios()
	if len(got) != len(want) {
		t.Fatalf("scenario count %d want %d", len(got), len(want))
	}
	wantByName := map[string]ScenarioResult{}
	for _, r := range want {
		wantByName[r.Name] = r
	}
	for _, r := range got {
		w, ok := wantByName[r.Name]
		if !ok {
			t.Errorf("unexpected scenario %s", r.Name)
			continue
		}
		if r.BytesAfter != w.BytesAfter || r.Saved != w.Saved || r.KeysAffected != w.KeysAffected {
			t.Errorf("scenario %s: streamed %+v != bounded %+v", r.Name, r, w)
		}
	}

	wantSplits := make(map[int]SplitPlan)
	for _, sh := range []int{2, 4, 8, 16} {
		wantSplits[sh] = EvaluateSplit(keys, sh, th)
	}
	for _, p := range ev.Splits() {
		w := wantSplits[p.Shards]
		if p.BytesAfter != w.BytesAfter || p.Saved != w.Saved {
			t.Errorf("split %d: streamed %+v != bounded %+v", p.Shards, p, w)
		}
	}
}

func hashKeyForTest(name string, n int) model.KeyMeta {
	km := model.KeyMeta{Key: name, Type: model.TypeHash, NumFields: n,
		Fields: make([][]byte, n), Values: make([][]byte, n)}
	for j := range km.Fields {
		km.Fields[j] = []byte("f")
		km.Values[j] = []byte("v")
	}
	return km
}

func TestSplitShrinksAndRePacks(t *testing.T) {
	th := model.DefaultThresholds()
	km := model.KeyMeta{Key: "big", Type: model.TypeHash, NumFields: 1000,
		Fields: make([][]byte, 1000), Values: make([][]byte, 1000)}
	for i := range km.Fields {
		km.Fields[i] = []byte("f")
		km.Values[i] = []byte("v")
	}
	if model.SizeKey(km, th).Value.Encoding != model.EncDict {
		t.Fatal("fixture must be a fat hash")
	}
	plan := EvaluateSplit([]model.KeyMeta{km}, 4, th)
	if plan.Saved <= 0 {
		t.Fatalf("split should save bytes: %+v", plan)
	}
	if plan.ShardMaxSize > 512 {
		t.Errorf("shards should fit the listpack entry line, max=%d", plan.ShardMaxSize)
	}
	if plan.OpCost <= 1.0 {
		t.Error("split operation cost must exceed baseline")
	}
}
