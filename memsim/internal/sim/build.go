package sim

import (
	"memsim/internal/model"
)

// buildValue allocates all value-side blocks for k, honoring k.Upgraded:
// a key that once crossed a line stays in the fat encoding regardless of
// current content, exactly as Redis behaves without an explicit rewrite.
func (s *Simulator) buildValue(k *SimKey) {
	km := k.Meta
	// First compute the encoding the *current* content would get.
	analytic := model.SizeKey(km, s.th)
	natural := analytic.Value.Encoding

	switch km.Type {
	case model.TypeString:
		k.Encoding = natural
		s.buildString(k)
	case model.TypeList:
		k.Encoding = model.EncQuickList
		s.buildList(k)
	case model.TypeHash:
		if k.Upgraded || natural == model.EncDict {
			k.Encoding = model.EncDict
			k.Upgraded = true
			s.buildHashFat(k)
		} else {
			k.Encoding = model.EncListpack
			s.buildHashPacked(k)
		}
	case model.TypeSet:
		if k.Upgraded || natural == model.EncDict {
			k.Encoding = model.EncDict
			k.Upgraded = true
			s.buildSetFat(k)
		} else if natural == model.EncIntset {
			k.Encoding = model.EncIntset
			s.buildSetIntset(k)
		} else {
			k.Encoding = model.EncListpack
			s.buildSetPacked(k)
		}
	case model.TypeZSet:
		if k.Upgraded || natural == model.EncSkipList {
			k.Encoding = model.EncSkipList
			k.Upgraded = true
			s.buildZsetFat(k)
		} else {
			k.Encoding = model.EncListpack
			s.buildZsetPacked(k)
		}
	}
}

func (s *Simulator) buildString(k *SimKey) {
	content := []byte(nil)
	if len(k.Meta.Members) > 0 {
		content = k.Meta.Members[0]
	}
	b := model.SizeStringValue(content)
	if b.Shared {
		return // no per-key value allocation
	}
	if b.Encoding == model.EncEmbstr {
		s.alloc(k, b.DataBytes) // single contiguous block
		return
	}
	if b.RobjBytes > 0 {
		s.alloc(k, model.SizeofRobj)
	}
	if b.DataBytes > 0 {
		s.alloc(k, model.SdsRawBytes(len(content)))
	}
}

func (s *Simulator) buildList(k *SimKey) {
	s.alloc(k, model.SizeofRobj)
	s.alloc(k, model.SizeofQL)
	for _, sp := range model.PlanListNodes(k.Meta.Members) {
		s.alloc(k, model.SizeofQLNode)
		if sp.Plain {
			s.alloc(k, model.SdsRawBytes(sp.SdsLen))
		} else {
			s.alloc(k, sp.Raw)
		}
	}
}

func (s *Simulator) buildHashPacked(k *SimKey) {
	s.alloc(k, model.SizeofRobj)
	entries := make([][]byte, 0, 2*len(k.Meta.Fields))
	for i := range k.Meta.Fields {
		entries = append(entries, k.Meta.Fields[i], k.Meta.Values[i])
	}
	s.alloc(k, model.LpRawBytes(entries...))
}

func (s *Simulator) buildHashFat(k *SimKey) {
	n := len(k.Meta.Fields)
	s.alloc(k, model.SizeofRobj)
	s.alloc(k, model.SizeofDictStruct)
	if n > 0 {
		exp := dictExp(n)
		if exp < k.peakDictExp {
			exp = k.peakDictExp // bucket array stays oversized after deletes
		}
		k.peakDictExp = exp
		s.alloc(k, (1<<exp)*8)
	}
	for i := 0; i < n; i++ {
		s.alloc(k, model.SizeofDictEntry)
		s.alloc(k, model.SdsRawBytes(len(k.Meta.Fields[i])))
		s.alloc(k, model.SdsRawBytes(len(k.Meta.Values[i])))
	}
}

func (s *Simulator) buildSetIntset(k *SimKey) {
	s.alloc(k, model.SizeofRobj)
	width := 2
	for _, m := range k.Meta.Members {
		if v, ok := model.TryParseInt(m); ok {
			if w := model.IntsetEncodingWidth(v); w > width {
				width = w
			}
		}
	}
	k.width = width
	s.alloc(k, model.IntsetRawBytes(len(k.Meta.Members), width))
}

func (s *Simulator) buildSetPacked(k *SimKey) {
	s.alloc(k, model.SizeofRobj)
	s.alloc(k, model.LpRawBytes(k.Meta.Members...))
}

func (s *Simulator) buildSetFat(k *SimKey) {
	n := len(k.Meta.Members)
	s.alloc(k, model.SizeofRobj)
	s.alloc(k, model.SizeofDictStruct)
	if n > 0 {
		exp := dictExp(n)
		if exp < k.peakDictExp {
			exp = k.peakDictExp
		}
		k.peakDictExp = exp
		s.alloc(k, (1<<exp)*8)
	}
	for _, m := range k.Meta.Members {
		s.alloc(k, model.SizeofDictEntry)
		s.alloc(k, model.SdsRawBytes(len(m)))
	}
}

func (s *Simulator) buildZsetPacked(k *SimKey) {
	s.alloc(k, model.SizeofRobj)
	entries := make([][]byte, 0, 2*len(k.Meta.Fields))
	for i := range k.Meta.Fields {
		entries = append(entries, k.Meta.Fields[i], k.Meta.Values[i])
	}
	s.alloc(k, model.LpRawBytes(entries...))
}

func (s *Simulator) buildZsetFat(k *SimKey) {
	n := len(k.Meta.Fields)
	s.alloc(k, model.SizeofRobj)
	s.alloc(k, model.SizeofZsetStruct)
	// dict half
	s.alloc(k, model.SizeofDictStruct)
	if n > 0 {
		exp := dictExp(n)
		if exp < k.peakDictExp {
			exp = k.peakDictExp
		}
		k.peakDictExp = exp
		s.alloc(k, (1<<exp)*8)
	}
	// skiplist half
	s.alloc(k, model.SizeofZsl)
	s.alloc(k, model.SizeofZslHeader)
	for i := 0; i < n; i++ {
		s.alloc(k, model.SizeofDictEntry)
		// dict member SDS + zsl node + zsl member SDS
		s.alloc(k, model.SdsRawBytes(len(k.Meta.Fields[i])))
		lvl := zslLevel(s.rng)
		s.alloc(k, 32+(lvl-1)*16)
		s.alloc(k, model.SdsRawBytes(len(k.Meta.Fields[i])))
	}
}
