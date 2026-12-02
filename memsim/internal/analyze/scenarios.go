package analyze

import (
	"memsim/internal/model"
)

// ScenarioResult compares a what-if configuration against the baseline.
type ScenarioResult struct {
	Name         string  `json:"name"`
	KeysAffected int     `json:"keys_affected"`
	BytesBefore  int64   `json:"bytes_before"`
	BytesAfter   int64   `json:"bytes_after"`
	Saved        int64   `json:"saved"`
	SavedPct     float64 `json:"saved_pct"`
	OpCost       float64 `json:"op_cost"`
	Note         string  `json:"note"`
}

// ThresholdScan evaluates a grid of threshold candidates over the retained
// key sample and returns the best savings per type family. The caller passes
// the full sample keys (kept compactly as KeyMeta) so resizing is exact.
func ThresholdScan(keys []model.KeyMeta, base model.Thresholds) []ScenarioResult {
	base.FillDefaults()
	baseline := totalBytes(keys, base)
	out := make([]ScenarioResult, 0, 6)

	// Hash entry threshold candidates around the 512 line.
	for _, cand := range []int{640, 768, 1024, 2048} {
		th := base
		th.HashMaxListpackEntries = cand
		out = append(out, compare("hash entries->"+itoa(cand), keys, base, th, baseline, 1.0))
	}
	// Hash value-length line.
	for _, cand := range []int{80, 96, 128} {
		th := base
		th.HashMaxListpackValue = cand
		out = append(out, compare("hash value->"+itoa(cand), keys, base, th, baseline, 1.0))
	}
	// Zset lines.
	for _, cand := range []int{192, 256, 512} {
		th := base
		th.ZsetMaxListpackEntries = cand
		r := compare("zset entries->"+itoa(cand), keys, base, th, baseline, 1.0)
		// Packed lookups over larger listpacks are O(n); scale the op cost
		// by the candidate/baseline scan length ratio for affected keys.
		r.OpCost = float64(cand) / float64(base.ZsetMaxListpackEntries)
		out = append(out, r)
	}
	for _, cand := range []int{96, 128, 192} {
		th := base
		th.ZsetMaxListpackValue = cand
		out = append(out, compare("zset value->"+itoa(cand), keys, base, th, baseline, 1.0))
	}
	// Set lines.
	for _, cand := range []int{1024, 2048} {
		th := base
		th.SetMaxIntsetEntries = cand
		th.SetMaxListpackEntries = cand
		out = append(out, compare("set entries->"+itoa(cand), keys, base, th, baseline, 1.0))
	}
	return out
}

// SplitPlan models sharding a fat container key into shardCount child keys by
// hashing field names, so every shard fits a packed encoding again.
type SplitPlan struct {
	Shards       int     `json:"shards"`
	BytesBefore  int64   `json:"bytes_before"`
	BytesAfter   int64   `json:"bytes_after"`
	Saved        int64   `json:"saved"`
	SavedPct     float64 `json:"saved_pct"`
	OpCost       float64 `json:"op_cost"`
	ShardMaxSize int     `json:"shard_max_size"`
}

// EvaluateSplit recomputes memory for the given keys as if each fat hash/zset
// were split into shards shards. Only keys currently in a fat encoding are
// affected; packed keys pass through unchanged.
func EvaluateSplit(keys []model.KeyMeta, shards int, th model.Thresholds) SplitPlan {
	th.FillDefaults()
	var before, after int64
	var affected, maxShard int
	for _, km := range keys {
		b := int64(model.SizeKey(km, th).Total)
		before += b
		if (km.Type != model.TypeHash && km.Type != model.TypeZSet) || shards <= 1 {
			after += b
			continue
		}
		kc := model.SizeKey(km, th)
		if kc.Value.Encoding == model.EncListpack {
			after += b
			continue
		}
		affected++
		n := km.Count()
		// Round-robin by field index: deterministic, near-equal shard sizes.
		base := n / shards
		rem := n % shards
		shardBytes := 0
		for s := 0; s < shards; s++ {
			cnt := base
			if s < rem {
				cnt++
			}
			if cnt > maxShard {
				maxShard = cnt
			}
			child := shardMeta(km, s, cnt, shards)
			sc := model.SizeKey(child, th)
			shardBytes += sc.Total
		}
		after += int64(shardBytes)
	}
	plan := SplitPlan{
		Shards: shards, BytesBefore: before, BytesAfter: after,
		Saved: before - after, ShardMaxSize: maxShard,
	}
	if before > 0 {
		plan.SavedPct = float64(plan.Saved) / float64(before) * 100
	}
	// A member op now touches one shard: extra key lookup per request, and
	// clients must compute the shard; charge a conservative 1.15x floor plus
	// coordination overhead proportional to shard count.
	plan.OpCost = 1.15 + 0.05*float64(shards-1)
	_ = affected
	return plan
}

func compare(name string, keys []model.KeyMeta, base, th model.Thresholds, baseBytes int64, op float64) ScenarioResult {
	after := totalBytes(keys, th)
	r := ScenarioResult{
		Name: name, BytesBefore: baseBytes, BytesAfter: after,
		Saved: baseBytes - after, OpCost: op,
	}
	if baseBytes > 0 {
		r.SavedPct = float64(r.Saved) / float64(baseBytes) * 100
	}
	for _, km := range keys {
		if model.SizeKey(km, base).Total != model.SizeKey(km, th).Total {
			r.KeysAffected++
		}
	}
	return r
}

func totalBytes(keys []model.KeyMeta, th model.Thresholds) int64 {
	var n int64
	for _, km := range keys {
		n += int64(model.SizeKey(km, th).Total)
	}
	return n
}

// shardMeta constructs one synthetic child key for split evaluation.
func shardMeta(parent model.KeyMeta, idx, cnt, total int) model.KeyMeta {
	child := model.KeyMeta{
		Key:  parent.Key + ":shard" + itoa(idx),
		Type: parent.Type, TTL: parent.TTL, NumFields: cnt,
	}
	start := idx * (parent.Count() / total)
	if idx < parent.Count()%total {
		start += idx
	} else {
		start += parent.Count() % total
	}
	end := start + cnt
	if end > parent.Count() {
		end = parent.Count()
	}
	switch parent.Type {
	case model.TypeHash:
		child.Fields = parent.Fields[start:end]
		child.Values = parent.Values[start:end]
	case model.TypeZSet:
		child.Fields = parent.Fields[start:end]
		child.Values = parent.Values[start:end]
	}
	return child
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
