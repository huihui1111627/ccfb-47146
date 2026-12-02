package sim

import (
	"memsim/internal/model"
)

// Upsert creates or fully rebuilds a key from its current content, but
// preserves history: if the object previously upgraded to a fat encoding it
// is rebuilt in that fat encoding even when the new content would fit a
// packed one again (Redis has no automatic downgrade path).
func (s *Simulator) Upsert(km model.KeyMeta) {
	if old, ok := s.keys[km.Key]; ok {
		s.destroyKey(old)
	}
	k := &SimKey{Meta: km, Blocks: map[int]int{}}
	s.keys[km.Key] = k

	// Main db entry + key SDS + optional expire entry.
	s.alloc(k, model.SizeofDictEntry)
	s.alloc(k, model.SdsRawBytes(len(km.Key)))
	if km.TTL > 0 {
		s.alloc(k, model.SizeofExpireEntry)
		s.ttlCount++
	}
	s.buildValue(k)
}

// RemoveField deletes one member/field from a container. In Redis the object
// keeps its encoding and its allocated containers; dict bucket arrays do not
// shrink below the force-resize ratio (5) while resize is inhibited, and
// listpacks free bytes in place but stay in their rounded allocation.
func (s *Simulator) RemoveField(key string) bool {
	k, ok := s.keys[key]
	if !ok {
		return false
	}
	switch k.Meta.Type {
	case model.TypeHash:
		if len(k.Meta.Fields) == 0 {
			return false
		}
		k.Meta.Fields = k.Meta.Fields[:len(k.Meta.Fields)-1]
		k.Meta.Values = k.Meta.Values[:len(k.Meta.Values)-1]
		k.Meta.NumFields--
	case model.TypeZSet:
		if len(k.Meta.Fields) == 0 {
			return false
		}
		k.Meta.Fields = k.Meta.Fields[:len(k.Meta.Fields)-1]
		k.Meta.Values = k.Meta.Values[:len(k.Meta.Values)-1]
		k.Meta.NumFields--
	case model.TypeSet, model.TypeList:
		if len(k.Meta.Members) == 0 {
			return false
		}
		k.Meta.Members = k.Meta.Members[:len(k.Meta.Members)-1]
		k.Meta.NumFields--
	default:
		return false
	}
	// Rebuild in place while keeping the (possibly fat) encoding flag.
	s.rebuildPreservingEncoding(k)
	return true
}

// Rewrite models an explicit rewrite (UNLINK+SET / DEBUG RELOAD / RDB
// restore): the object is rebuilt from scratch, so encodings re-evaluate and
// spare allocations are returned. This is the only operation that can shrink
// a fat encoding back to a packed one.
func (s *Simulator) Rewrite(key string) bool {
	k, ok := s.keys[key]
	if !ok {
		return false
	}
	km := k.Meta
	hadTTL := km.TTL > 0
	s.destroyKey(k)
	delete(s.keys, key)
	// A from-scratch rewrite evaluates bucket sizing from current content,
	// so peakDictExp starts at zero again.
	fresh := &SimKey{Meta: km, Blocks: map[int]int{}}
	s.keys[key] = fresh
	s.alloc(fresh, model.SizeofDictEntry)
	s.alloc(fresh, model.SdsRawBytes(len(km.Key)))
	if hadTTL {
		s.alloc(fresh, model.SizeofExpireEntry)
	}
	s.buildValue(fresh)
	return true
}

// RewriteFatKeys rewrites every live key currently stuck in a fat encoding.
// It returns the keys rewritten and the bytes reclaimed.
func (s *Simulator) RewriteFatKeys() (keys int, reclaimed int64) {
	var targets []string
	for name, k := range s.keys {
		switch k.Encoding {
		case model.EncDict, model.EncSkipList:
			targets = append(targets, name)
		}
	}
	for _, name := range targets {
		before := s.keys[name].Bytes
		s.Rewrite(name)
		reclaimed += int64(before - s.keys[name].Bytes)
		keys++
	}
	return keys, reclaimed
}

// Delete removes a key entirely (like DEL/UNLINK).
func (s *Simulator) Delete(key string) bool {
	k, ok := s.keys[key]
	if !ok {
		return false
	}
	if k.Meta.TTL > 0 {
		s.ttlCount--
	}
	s.destroyKey(k)
	delete(s.keys, key)
	return true
}

func (s *Simulator) destroyKey(k *SimKey) {
	for usable, c := range k.Blocks {
		for i := 0; i < c; i++ {
			s.free(k, usable)
		}
	}
}

// rebuildPreservingEncoding tears down value blocks and rebuilds the value
// without clearing the Upgraded flag, mirroring in-place shrink behavior.
func (s *Simulator) rebuildPreservingEncoding(k *SimKey) {
	// Remove value-side blocks: everything except the first three classes
	// allocated in Upsert (main entry, key SDS, maybe expire). Easiest:
	// destroy all then re-allocate the fixed key-side blocks.
	hadTTL := k.Meta.TTL > 0
	s.destroyKey(k)
	s.alloc(k, model.SizeofDictEntry)
	s.alloc(k, model.SdsRawBytes(len(k.Meta.Key)))
	if hadTTL {
		s.alloc(k, model.SizeofExpireEntry)
	}
	s.buildValue(k)
}
