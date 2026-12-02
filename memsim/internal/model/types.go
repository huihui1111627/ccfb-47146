package model

import "time"

// Value types, mirroring OBJ_STRING..OBJ_ZSET.
type ValueType int

const (
	TypeString ValueType = iota
	TypeList
	TypeHash
	TypeSet
	TypeZSet
)

func (t ValueType) String() string {
	return [...]string{"string", "list", "hash", "set", "zset"}[t]
}

// Encoding identifiers, mirroring OBJ_ENCODING_*.
type Encoding int

const (
	EncNone   Encoding = iota
	EncInt             // OBJ_ENCODING_INT: long in robj->ptr, no value allocation
	EncEmbstr          // OBJ_ENCODING_EMBSTR: one contiguous robj+SDS block, <=44 bytes SDS
	EncRaw             // OBJ_ENCODING_RAW
	EncListpack
	EncIntset
	EncDict // OBJ_ENCODING_HT for hash/set
	EncSkipList
	EncQuickList // OBJ_ENCODING_QUICKLIST for lists
)

func (e Encoding) String() string {
	return [...]string{"none", "int", "embstr", "raw", "listpack", "intset",
		"dict(ht)", "skiplist", "quicklist"}[e]
}

// Sizes from server.h / object.c / dict.h / t_zset.h / quicklist.h, 64-bit.
const (
	SizeofRobj = 16 // type(4)+encoding(4)+lru(4)+refcount(4)
	// Embedded strings allocate one block: robj + SDS(hdr+len+1).
	SizeofDictStruct = 56 // dict (dict.h): type(8)+2 table ptrs(16)+2 used(16)+rehashidx(8)+pauserehash(2)+2 exp(2)
	SizeofDictEntry  = 24 // dict.c: key(8)+v union(8)+next(8)
	SizeofZsetStruct = 16 // t_zset.h: dict *dict + zskiplist *zsl
	SizeofZsl        = 32 // zskiplist: header(8)+tail(8)+length(8)+level(4)+pad(4)
	SizeofZslHeader  = 32 // header node: backward(8)+ele(8)+score(8)+1 level (forward 8+span 8)
	SizeofZslLevel   = 16 // each extra zskiplistLevel: forward(8)+span(8)
	SizeofQL         = 40 // quicklist
	SizeofQLNode     = 32 // quicklistNode
	// redisExpireEntry in the main db->expires dict: key=main dict key ptr
	// (shared, no extra allocation), value=int64 stored in dictEntry union,
	// so only the entry itself is charged.
	SizeofExpireEntry = SizeofDictEntry
)

// OBJ_ENCODING_EMBSTR_SIZE_LIMIT (object.c): SDS payload <= 44 -> embstr.
const EmbstrSizeLimit = 44

// OBJ_SHARED_INTEGERS (server.h default 10000): values 0..9999 that parse as
// integers resolve to shared refcounted objects; no per-value allocation.
const SharedIntegers = 10000

// Thresholds are the encoding-conversion configuration knobs. Zero values on
// a field mean "use the redis.conf default".
type Thresholds struct {
	HashMaxListpackEntries int // hash-max-listpack-entries, default 512
	HashMaxListpackValue   int // hash-max-listpack-value,   default 64
	SetMaxIntsetEntries    int // set-max-intset-entries,     default 512
	SetMaxListpackEntries  int // set-max-listpack-entries,   default 128
	SetMaxListpackValue    int // set-max-listpack-value,     default 64
	ZsetMaxListpackEntries int // zset-max-listpack-entries,  default 128
	ZsetMaxListpackValue   int // zset-max-listpack-value,    default 64
	ListMaxListpackSize    int // list-max-listpack-size,     default -2 (8 KiB/node)
}

// DefaultThresholds returns the redis.conf shipping defaults (Redis 7.2).
func DefaultThresholds() Thresholds {
	return Thresholds{
		HashMaxListpackEntries: 512,
		HashMaxListpackValue:   64,
		SetMaxIntsetEntries:    512,
		SetMaxListpackEntries:  128,
		SetMaxListpackValue:    64,
		ZsetMaxListpackEntries: 128,
		ZsetMaxListpackValue:   64,
		ListMaxListpackSize:    -2,
	}
}

func (t *Thresholds) fillDefaults() {
	d := DefaultThresholds()
	if t.HashMaxListpackEntries == 0 {
		t.HashMaxListpackEntries = d.HashMaxListpackEntries
	}
	if t.HashMaxListpackValue == 0 {
		t.HashMaxListpackValue = d.HashMaxListpackValue
	}
	if t.SetMaxIntsetEntries == 0 {
		t.SetMaxIntsetEntries = d.SetMaxIntsetEntries
	}
	if t.SetMaxListpackEntries == 0 {
		t.SetMaxListpackEntries = d.SetMaxListpackEntries
	}
	if t.SetMaxListpackValue == 0 {
		t.SetMaxListpackValue = d.SetMaxListpackValue
	}
	if t.ZsetMaxListpackEntries == 0 {
		t.ZsetMaxListpackEntries = d.ZsetMaxListpackEntries
	}
	if t.ZsetMaxListpackValue == 0 {
		t.ZsetMaxListpackValue = d.ZsetMaxListpackValue
	}
	if t.ListMaxListpackSize == 0 {
		t.ListMaxListpackSize = d.ListMaxListpackSize
	}
}

// FillDefaults is the exported form for other packages.
func (t *Thresholds) FillDefaults() { t.fillDefaults() }

// KeyMeta is everything about one sampled key needed to size it.
type KeyMeta struct {
	Key       string
	Type      ValueType
	TTL       time.Duration // 0 = no expiration
	Members   [][]byte      // set members / list entries (values for hash/zset use pair fields)
	Fields    [][]byte      // hash field names or zset member names
	Values    [][]byte      // hash field values; zset scores are encoded text in the same order
	NumFields int           // member count (filled by generator; len(Members)/len(Fields) fallback)
}

// Count returns the member/field cardinality of the value.
func (k KeyMeta) Count() int {
	if k.NumFields > 0 {
		return k.NumFields
	}
	if len(k.Fields) > 0 {
		return len(k.Fields)
	}
	return len(k.Members)
}
