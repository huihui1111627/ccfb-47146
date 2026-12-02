package analyze

import (
	"memsim/internal/model"
)

// StreamingEvaluator accumulates every what-if scenario in a single replay
// pass, without retaining keys. It mirrors ThresholdScan / EvaluateSplit but
// keeps O(scenarios) state instead of O(keys), so the 200k-key sample and
// larger exports stay flat in memory.
type StreamingEvaluator struct {
	base       model.Thresholds
	thresholds []namedThreshold
	shards     []int

	baseBytes int64
	// per threshold candidate: after-bytes and affected-key count.
	thAfter  []int64
	thAffect []int
	// per shard count: before/after totals.
	spBefore []int64
	spAfter  []int64
	spMax    []int
}

type namedThreshold struct {
	name  string
	apply func(*model.Thresholds)
}

// NewStreamingEvaluator builds the evaluator with the same candidate grid as
// ThresholdScan plus shard counts 2/4/8/16.
func NewStreamingEvaluator(base model.Thresholds) *StreamingEvaluator {
	base.FillDefaults()
	e := &StreamingEvaluator{
		base: base,
		thresholds: []namedThreshold{
			{"hash entries->640", func(t *model.Thresholds) { t.HashMaxListpackEntries = 640 }},
			{"hash entries->768", func(t *model.Thresholds) { t.HashMaxListpackEntries = 768 }},
			{"hash entries->1024", func(t *model.Thresholds) { t.HashMaxListpackEntries = 1024 }},
			{"hash entries->2048", func(t *model.Thresholds) { t.HashMaxListpackEntries = 2048 }},
			{"hash value->80", func(t *model.Thresholds) { t.HashMaxListpackValue = 80 }},
			{"hash value->96", func(t *model.Thresholds) { t.HashMaxListpackValue = 96 }},
			{"hash value->128", func(t *model.Thresholds) { t.HashMaxListpackValue = 128 }},
			{"zset entries->192", func(t *model.Thresholds) { t.ZsetMaxListpackEntries = 192 }},
			{"zset entries->256", func(t *model.Thresholds) { t.ZsetMaxListpackEntries = 256 }},
			{"zset entries->512", func(t *model.Thresholds) { t.ZsetMaxListpackEntries = 512 }},
			{"zset value->96", func(t *model.Thresholds) { t.ZsetMaxListpackValue = 96 }},
			{"zset value->128", func(t *model.Thresholds) { t.ZsetMaxListpackValue = 128 }},
			{"zset value->192", func(t *model.Thresholds) { t.ZsetMaxListpackValue = 192 }},
			{"set entries->1024", func(t *model.Thresholds) {
				t.SetMaxIntsetEntries = 1024
				t.SetMaxListpackEntries = 1024
			}},
			{"set entries->2048", func(t *model.Thresholds) {
				t.SetMaxIntsetEntries = 2048
				t.SetMaxListpackEntries = 2048
			}},
		},
		shards: []int{2, 4, 8, 16},
	}
	e.thAfter = make([]int64, len(e.thresholds))
	e.thAffect = make([]int, len(e.thresholds))
	e.spBefore = make([]int64, len(e.shards))
	e.spAfter = make([]int64, len(e.shards))
	e.spMax = make([]int, len(e.shards))
	return e
}

// Add folds one key into every scenario.
func (e *StreamingEvaluator) Add(km model.KeyMeta) {
	baseCost := model.SizeKey(km, e.base).Total
	e.baseBytes += int64(baseCost)

	for i, nt := range e.thresholds {
		cand := e.base
		nt.apply(&cand)
		cost := model.SizeKey(km, cand).Total
		e.thAfter[i] += int64(cost)
		if cost != baseCost {
			e.thAffect[i]++
		}
	}

	for i, sh := range e.shards {
		e.spBefore[i] += int64(baseCost)
		e.spAfter[i] += int64(evalOneSplit(km, sh, e.base, &e.spMax[i]))
	}
}

// Scenarios returns the threshold grid as ScenarioResult rows.
func (e *StreamingEvaluator) Scenarios() []ScenarioResult {
	out := make([]ScenarioResult, 0, len(e.thresholds))
	for i, nt := range e.thresholds {
		r := ScenarioResult{
			Name: nt.name, KeysAffected: e.thAffect[i],
			BytesBefore: e.baseBytes, BytesAfter: e.thAfter[i],
			Saved: e.baseBytes - e.thAfter[i], OpCost: 1.0,
		}
		if e.baseBytes > 0 {
			r.SavedPct = float64(r.Saved) / float64(e.baseBytes) * 100
		}
		switch nt.name {
		case "zset entries->192":
			r.OpCost = 192.0 / float64(e.base.ZsetMaxListpackEntries)
		case "zset entries->256":
			r.OpCost = 256.0 / float64(e.base.ZsetMaxListpackEntries)
		case "zset entries->512":
			r.OpCost = 512.0 / float64(e.base.ZsetMaxListpackEntries)
		}
		out = append(out, r)
	}
	return out
}

// Splits returns the sharding plans as SplitPlan rows.
func (e *StreamingEvaluator) Splits() []SplitPlan {
	out := make([]SplitPlan, 0, len(e.shards))
	for i, sh := range e.shards {
		p := SplitPlan{
			Shards: sh, BytesBefore: e.spBefore[i], BytesAfter: e.spAfter[i],
			Saved: e.spBefore[i] - e.spAfter[i], ShardMaxSize: e.spMax[i],
			OpCost: 1.15 + 0.05*float64(sh-1),
		}
		if e.spBefore[i] > 0 {
			p.SavedPct = float64(p.Saved) / float64(e.spBefore[i]) * 100
		}
		out = append(out, p)
	}
	return out
}

// evalOneSplit sizes one key under a shard count; non-container or already
// packed keys pass through unchanged.
func evalOneSplit(km model.KeyMeta, shards int, th model.Thresholds, maxShard *int) int {
	base := model.SizeKey(km, th).Total
	if (km.Type != model.TypeHash && km.Type != model.TypeZSet) || shards <= 1 {
		return base
	}
	if model.SizeKey(km, th).Value.Encoding == model.EncListpack {
		return base
	}
	n := km.Count()
	cnt := n / shards
	rem := n % shards
	total := 0
	for s := 0; s < shards; s++ {
		c := cnt
		if s < rem {
			c++
		}
		if c > *maxShard {
			*maxShard = c
		}
		child := shardMeta(km, s, c, shards)
		total += model.SizeKey(child, th).Total
	}
	return total
}
