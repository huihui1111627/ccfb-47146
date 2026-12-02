package sim

import (
	"memsim/internal/model"
)

// WorkloadEvent is one replayed operation.
type WorkloadEvent struct {
	Op  string // "upsert", "remove", "delete", "rewrite"
	Key model.KeyMeta
}

// ReplayStats captures encoding-transition evidence over a workload.
type ReplayStats struct {
	StuckFatKeys   int            `json:"stuck_fat_keys"`
	StuckKeyNames  []string       `json:"stuck_key_names"`
	Transitions    map[string]int `json:"transitions"`
	Rewritten      int            `json:"rewritten"`
	ReclaimedBytes int64          `json:"reclaimed_bytes"`
}

// Replay runs an event stream against a fresh simulator and returns evidence
// of the one-way encoding behavior plus the rewrite remedy.
func Replay(events []WorkloadEvent, th model.Thresholds, seed uint64) (*Simulator, ReplayStats) {
	s := New(th, seed)
	st := ReplayStats{Transitions: map[string]int{}}
	for _, ev := range events {
		switch ev.Op {
		case "upsert":
			before := model.EncNone
			if old, ok := s.keys[ev.Key.Key]; ok {
				before = old.Encoding
			}
			s.Upsert(ev.Key)
			after := s.keys[ev.Key.Key].Encoding
			if before != model.EncNone && before != after {
				st.Transitions[ev.Key.Type.String()+":"+before.String()+"->"+after.String()]++
			}
		case "remove":
			s.RemoveField(ev.Key.Key)
		case "delete":
			s.Delete(ev.Key.Key)
		case "rewrite":
			s.Rewrite(ev.Key.Key)
			st.Rewritten++
		}
	}

	// Identify stuck keys: fat encoding but content would now pack.
	for name, k := range s.keys {
		natural := model.SizeKey(k.Meta, s.th).Value.Encoding
		if (k.Encoding == model.EncDict || k.Encoding == model.EncSkipList) &&
			(natural == model.EncListpack || natural == model.EncIntset) {
			st.StuckFatKeys++
			if len(st.StuckKeyNames) < 1000 {
				st.StuckKeyNames = append(st.StuckKeyNames, name)
			}
		}
	}

	// Apply the remedy and measure reclaimed memory.
	before := s.PerKeyBytes()
	st.Rewritten, st.ReclaimedBytes = s.RewriteFatKeys()
	_ = before
	return s, st
}

// BuildShrinkWorkload constructs the canonical incident scenario:
// container keys grow past an encoding line, then have fields removed until
// their content would fit the packed encoding again — but their encoding and
// allocations stay fat until an explicit rewrite.
func BuildShrinkWorkload(seed uint64, keys int) []WorkloadEvent {
	events := make([]WorkloadEvent, 0, keys*3)
	mkHash := func(name string, n int) model.KeyMeta {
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
	for i := 0; i < keys; i++ {
		name := "shrink:" + itoa(i)
		// phase 1: a small packed hash (100 fields, well under 512)
		events = append(events, WorkloadEvent{Op: "upsert", Key: mkHash(name, 100)})
		// phase 2: grow past the line to 560 fields -> listpack->dict
		events = append(events, WorkloadEvent{Op: "upsert", Key: mkHash(name, 560)})
		// phase 3: remove fields down to 200 (content would fit listpack)
		for j := 0; j < 360; j++ {
			events = append(events, WorkloadEvent{Op: "remove", Key: model.KeyMeta{Key: name}})
		}
	}
	return events
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func newRng(seed uint64) uint64 { return seed }
