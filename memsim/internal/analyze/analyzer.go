package analyze

import (
	"sort"

	"memsim/internal/model"
)

// BoundaryClass categorizes how close a packed key is to its encoding line.
type BoundaryClass int

const (
	BoundaryNone      BoundaryClass = iota
	BoundaryUnderNear               // within 10% under an entries threshold, or value within 8 bytes of the line
	BoundaryOverJust                // just crossed (count <= threshold*1.1 or offending value <= limit+16)
	BoundaryOverFar
)

// KeyReport is the per-key analysis row.
type KeyReport struct {
	Key      string          `json:"key"`
	Type     model.ValueType `json:"type"`
	Encoding model.Encoding  `json:"encoding"`
	Count    int             `json:"count"`
	Bytes    int             `json:"bytes"`
	Naive    int             `json:"naive"`
	Ratio    float64         `json:"ratio"`
	Boundary BoundaryClass   `json:"boundary"`
	Reason   string          `json:"reason"`
	TTL      bool            `json:"ttl"`
}

// TypeAgg aggregates memory by (type, encoding).
type TypeAgg struct {
	Type     model.ValueType `json:"type"`
	Encoding model.Encoding  `json:"encoding"`
	Keys     int             `json:"keys"`
	Bytes    int64           `json:"bytes"`
	Naive    int64           `json:"naive_bytes"`
}

// Report is the full analyzer output for a sample.
type Report struct {
	SampleKeys   int         `json:"sample_keys"`
	TotalBytes   int64       `json:"total_bytes"`
	NaiveBytes   int64       `json:"naive_bytes"`
	MainDictOver int64       `json:"main_dict_overhead"`
	ByAgg        []TypeAgg   `json:"by_agg"`
	Keys         []KeyReport `json:"boundary_keys"`
	OverLines    []KeyReport `json:"over_lines"`
	UnderNear    []KeyReport `json:"under_near"`
}

// Analyzer processes streamed keys and keeps bounded state.
type Analyzer struct {
	th        model.Thresholds
	agg       map[aggKey]*TypeAgg
	rep       Report
	overLimit int
}

type aggKey struct {
	t model.ValueType
	e model.Encoding
}

// NewAnalyzer builds an analyzer with the given threshold configuration.
func NewAnalyzer(th model.Thresholds, retain int) *Analyzer {
	th.FillDefaults()
	return &Analyzer{
		th:        th,
		agg:       map[aggKey]*TypeAgg{},
		overLimit: retain,
	}
}

// Add sizes one key and folds it into the running report.
func (a *Analyzer) Add(km model.KeyMeta) {
	kc := model.SizeKey(km, a.th)
	a.rep.SampleKeys++
	a.rep.TotalBytes += int64(kc.Total)
	a.rep.NaiveBytes += int64(kc.NaiveBytes)

	k := aggKey{kc.Value.Type, kc.Value.Encoding}
	ag, ok := a.agg[k]
	if !ok {
		ag = &TypeAgg{Type: k.t, Encoding: k.e}
		a.agg[k] = ag
	}
	ag.Keys++
	ag.Bytes += int64(kc.Total)
	ag.Naive += int64(kc.NaiveBytes)

	bc, reason := a.classify(km, kc)
	row := KeyReport{
		Key: km.Key, Type: km.Type, Encoding: kc.Value.Encoding,
		Count: km.Count(), Bytes: kc.Total, Naive: kc.NaiveBytes,
		Ratio: safeRatio(kc.Total, kc.NaiveBytes), Boundary: bc,
		Reason: reason, TTL: km.TTL > 0,
	}
	switch bc {
	case BoundaryOverJust, BoundaryOverFar:
		a.rep.OverLines = appendBounded(a.rep.OverLines, row, a.overLimit)
	case BoundaryUnderNear:
		a.rep.UnderNear = appendBounded(a.rep.UnderNear, row, a.overLimit)
	}
	if bc != BoundaryNone {
		a.rep.Keys = appendBounded(a.rep.Keys, row, a.overLimit*2)
	}
}

// Finalize sorts retained rows and returns the finished report.
func (a *Analyzer) Finalize() Report {
	for _, ag := range a.agg {
		a.rep.ByAgg = append(a.rep.ByAgg, *ag)
	}
	sort.Slice(a.rep.ByAgg, func(i, j int) bool {
		if a.rep.ByAgg[i].Type != a.rep.ByAgg[j].Type {
			return a.rep.ByAgg[i].Type < a.rep.ByAgg[j].Type
		}
		return a.rep.ByAgg[i].Encoding < a.rep.ByAgg[j].Encoding
	})
	less := func(s []KeyReport) func(i, j int) bool {
		return func(i, j int) bool { return s[i].Bytes > s[j].Bytes }
	}
	sort.Slice(a.rep.OverLines, less(a.rep.OverLines))
	sort.Slice(a.rep.UnderNear, less(a.rep.UnderNear))
	sort.Slice(a.rep.Keys, less(a.rep.Keys))
	return a.rep
}

// classify decides the boundary status of a key relative to its thresholds.
func (a *Analyzer) classify(km model.KeyMeta, kc model.KeyCost) (BoundaryClass, string) {
	th := a.th
	n := km.Count()
	switch km.Type {
	case model.TypeHash:
		return classifyPacked(n, maxLen(km.Fields, km.Values), th.HashMaxListpackEntries,
			th.HashMaxListpackValue, kc.Value.Encoding == model.EncListpack, kc.Value.ConvertReason)
	case model.TypeSet:
		if kc.Value.Encoding == model.EncIntset {
			if n >= th.SetMaxIntsetEntries*9/10 {
				return BoundaryUnderNear, "intset entries near 512"
			}
			return BoundaryNone, ""
		}
		return classifyPacked(n, maxLen(km.Members, nil), th.SetMaxListpackEntries,
			th.SetMaxListpackValue, kc.Value.Encoding == model.EncListpack, kc.Value.ConvertReason)
	case model.TypeZSet:
		return classifyPacked(n, maxLen(km.Fields, nil), th.ZsetMaxListpackEntries,
			th.ZsetMaxListpackValue, kc.Value.Encoding == model.EncListpack, kc.Value.ConvertReason)
	}
	return BoundaryNone, ""
}

func classifyPacked(n, maxVal, maxEntries, maxValLen int, packed bool, reason string) (BoundaryClass, string) {
	if packed {
		if n >= maxEntries*9/10 {
			return BoundaryUnderNear, "entries within 10% under line"
		}
		if maxVal >= maxValLen-8 {
			return BoundaryUnderNear, "value within 8 bytes of line"
		}
		return BoundaryNone, ""
	}
	// Fat encoding. "Just over" if the crossing is close to the line.
	if reason == "value" && maxVal <= maxValLen+16 {
		return BoundaryOverJust, "single value crossed length line"
	}
	if reason == "entries" && n <= maxEntries*11/10 {
		return BoundaryOverJust, "entry count just over line"
	}
	if reason == "intset-count" {
		return BoundaryOverJust, "intset count line crossed"
	}
	return BoundaryOverFar, reason
}

func maxLen(a, b [][]byte) int {
	m := 0
	for _, x := range a {
		if len(x) > m {
			m = len(x)
		}
	}
	for _, x := range b {
		if len(x) > m {
			m = len(x)
		}
	}
	return m
}

func safeRatio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

func appendBounded(s []KeyReport, r KeyReport, limit int) []KeyReport {
	if len(s) < limit {
		return append(s, r)
	}
	// Keep the heaviest rows: replace the smallest when full.
	minIdx := 0
	for i := 1; i < len(s); i++ {
		if s[i].Bytes < s[minIdx].Bytes {
			minIdx = i
		}
	}
	if r.Bytes > s[minIdx].Bytes {
		s[minIdx] = r
	}
	return s
}
