package analyze

import (
	"bufio"
	"encoding/json"
	"io"
	"time"

	"memsim/internal/model"
)

// LoadJSONL streams a key export (one KeyJSON per line) into KeyMeta records.
func LoadJSONL(r io.Reader, fn func(model.KeyMeta) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var k genKey
		if err := json.Unmarshal(line, &k); err != nil {
			return err
		}
		km := model.KeyMeta{
			Key:       k.Key,
			TTL:       time.Duration(k.TTLms) * time.Millisecond,
			NumFields: k.Count,
		}
		switch k.Type {
		case "string":
			km.Type = model.TypeString
			km.Members = toBytes(k.Members)
		case "list":
			km.Type = model.TypeList
			km.Members = toBytes(k.Members)
		case "hash":
			km.Type = model.TypeHash
			km.Fields = toBytes(k.Fields)
			km.Values = toBytes(k.Values)
		case "set":
			km.Type = model.TypeSet
			km.Members = toBytes(k.Members)
		case "zset":
			km.Type = model.TypeZSet
			km.Fields = toBytes(k.Fields)
			km.Values = toBytes(k.Scores)
		default:
			continue
		}
		if err := fn(km); err != nil {
			return err
		}
	}
	return sc.Err()
}

type genKey struct {
	Key     string   `json:"key"`
	Type    string   `json:"type"`
	TTLms   int64    `json:"ttl_ms,omitempty"`
	Count   int      `json:"count"`
	Fields  []string `json:"fields,omitempty"`
	Values  []string `json:"values,omitempty"`
	Members []string `json:"members,omitempty"`
	Scores  []string `json:"scores,omitempty"`
}

func toBytes(in []string) [][]byte {
	out := make([][]byte, len(in))
	for i, s := range in {
		out[i] = []byte(s)
	}
	return out
}
