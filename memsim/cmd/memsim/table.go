package main

import (
	"fmt"
	"io"
	"strconv"

	"memsim/internal/model"
)

// printTables emits the acceptance artifact: single-key byte counts for every
// type/encoding across a grid of member counts and member lengths.
func printTables(w io.Writer) {
	th := model.DefaultThresholds()
	fmt.Fprintln(w, "# single-key memory tables (allocator-rounded, key name = 8 chars, no TTL)")
	fmt.Fprintln(w, "# columns: members/fields count, member length -> bytes [encoding]")

	// --- strings across content length ---
	fmt.Fprintln(w, "\n## STRING")
	fmt.Fprintf(w, "%-8s %-10s %s\n", "len", "bytes", "encoding")
	for _, n := range []int{0, 5, 10, 31, 32, 44, 45, 100, 255, 256, 1024, 16384} {
		b := make([]byte, n)
		for i := range b {
			b[i] = 'x'
		}
		sb := model.SizeStringValue(b)
		fmt.Fprintf(w, "%-8d %-10d %s\n", n, sb.Total+keySide(), sb.Encoding)
	}
	// integer strings
	for _, v := range []string{"0", "42", "9999", "10000", "12345678900"} {
		sb := model.SizeStringValue([]byte(v))
		enc := sb.Encoding.String()
		if sb.Shared {
			enc += "(shared)"
		}
		fmt.Fprintf(w, "int %-5s %-10d %s\n", v, sb.Total+keySide(), enc)
	}

	hashGrid(w, "HASH", th, func(n, vlen int) model.KeyValueResult {
		f, v := gridHash(n, vlen)
		return model.SizeHash(f, v, th)
	}, 512, 64)

	setGrid(w, th)
	zsetGrid(w, th)
	listGrid(w, th)

	// --- TTL overhead illustration on a small hash ---
	fmt.Fprintln(w, "\n## TTL overhead (same key, with vs without expiration)")
	f, v := gridHash(20, 16)
	noTTL := model.SizeKey(model.KeyMeta{Key: "k:123456", Type: model.TypeHash, Fields: f, Values: v}, th)
	withTTL := model.SizeKey(model.KeyMeta{Key: "k:123456", Type: model.TypeHash, Fields: f, Values: v, TTL: 1}, th)
	fmt.Fprintf(w, "without TTL: %d B, with TTL: %d B, delta=%d B (dictEntry in db->expires)\n",
		noTTL.Total, withTTL.Total, withTTL.Total-noTTL.Total)
}

func keySide() int {
	// 8-char key: SDS raw = 1+8+1 = 10 -> 16; main dictEntry 24 -> 32.
	return model.SdsUsable(8) + model.JemallocRound(model.SizeofDictEntry)
}

func gridHash(n, vlen int) (fields, values [][]byte) {
	fields = make([][]byte, n)
	values = make([][]byte, n)
	for i := 0; i < n; i++ {
		fields[i] = []byte("f" + strconv.Itoa(i))
		values[i] = make([]byte, vlen)
		for j := range values[i] {
			values[i][j] = 'v'
		}
	}
	return
}

func hashGrid(w io.Writer, title string, th model.Thresholds,
	size func(n, vlen int) model.KeyValueResult, entryLine, valueLine int) {
	fmt.Fprintf(w, "\n## %s (lines: entries=%d, value=%d)\n", title, entryLine, valueLine)
	fmt.Fprintf(w, "%-8s %-10s %-10s %-10s %s\n", "fields", "vlen=16", "vlen=64", "vlen=80", "encoding@16")
	for _, n := range []int{1, 10, 50, 100, 256, 500, 512, 513, 600, 1000, 2000} {
		r16 := size(n, 16)
		r64 := size(n, 64)
		r80 := size(n, 80)
		fmt.Fprintf(w, "%-8d %-10d %-10d %-10d %s\n", n,
			r16.Total+keySide(), r64.Total+keySide(), r80.Total+keySide(), r16.Encoding)
	}
}

func setGrid(w io.Writer, th model.Thresholds) {
	fmt.Fprintf(w, "\n## SET (intset line=512, listpack line=128/64)\n")
	fmt.Fprintf(w, "%-8s %-14s %-14s %-14s\n", "members", "pure-int", "text len=16", "text len=80")
	for _, n := range []int{1, 10, 100, 128, 129, 200, 500, 512, 513, 1000, 5000} {
		intMembers := make([][]byte, n)
		txt16 := make([][]byte, n)
		txt80 := make([][]byte, n)
		for i := 0; i < n; i++ {
			intMembers[i] = []byte(strconv.Itoa(i))
			txt16[i] = []byte(fmt16(i))
			txt80[i] = make([]byte, 80)
			for j := range txt80[i] {
				txt80[i][j] = 'm'
			}
		}
		ri := model.SizeSet(intMembers, th)
		r16 := model.SizeSet(txt16, th)
		r80 := model.SizeSet(txt80, th)
		fmt.Fprintf(w, "%-8d %-14s %-14s %-14s\n", n,
			fmt.Sprintf("%d[%s]", ri.Total+keySide(), shortEnc(ri.Encoding)),
			fmt.Sprintf("%d[%s]", r16.Total+keySide(), shortEnc(r16.Encoding)),
			fmt.Sprintf("%d[%s]", r80.Total+keySide(), shortEnc(r80.Encoding)))
	}
}

func zsetGrid(w io.Writer, th model.Thresholds) {
	fmt.Fprintf(w, "\n## ZSET (lines: entries=128, member=64)\n")
	fmt.Fprintf(w, "%-8s %-16s %-16s %s\n", "members", "member len=8", "member len=64", "member len=80")
	for _, n := range []int{1, 10, 50, 100, 128, 129, 200, 500, 1000} {
		row := func(mlen int) string {
			mem := make([][]byte, n)
			sc := make([][]byte, n)
			for i := 0; i < n; i++ {
				mem[i] = make([]byte, mlen)
				for j := range mem[i] {
					mem[i][j] = 'm'
				}
				sc[i] = []byte("1.5")
			}
			r := model.SizeZSet(mem, sc, th)
			return fmt.Sprintf("%d[%s]", r.Total+keySide(), shortEnc(r.Encoding))
		}
		fmt.Fprintf(w, "%-8d %-16s %-16s %s\n", n, row(8), row(64), row(80))
	}
}

func listGrid(w io.Writer, th model.Thresholds) {
	fmt.Fprintln(w, "\n## LIST (quicklist, 8 KiB per listpack node)")
	fmt.Fprintf(w, "%-8s %-14s %s\n", "entries", "entry len=16", "entry len=256")
	for _, n := range []int{1, 10, 100, 500, 1000, 5000, 10000} {
		row := func(elen int) string {
			e := make([][]byte, n)
			for i := range e {
				e[i] = make([]byte, elen)
				for j := range e[i] {
					e[i][j] = 'l'
				}
			}
			r := model.SizeList(e, th)
			return fmt.Sprintf("%d[nodes=%d]", r.Total+keySide(), model.ListNodeCount(e))
		}
		fmt.Fprintf(w, "%-8d %-14s %s\n", n, row(16), row(256))
	}
}

func shortEnc(e model.Encoding) string {
	switch e {
	case model.EncListpack:
		return "lp"
	case model.EncIntset:
		return "iset"
	case model.EncDict:
		return "dict"
	case model.EncSkipList:
		return "zsl"
	case model.EncQuickList:
		return "ql"
	case model.EncInt:
		return "int"
	case model.EncEmbstr:
		return "emb"
	case model.EncRaw:
		return "raw"
	}
	return e.String()
}

func fmt16(i int) string {
	s := strconv.Itoa(i)
	for len(s) < 16 {
		s = "m" + s
	}
	return s
}
