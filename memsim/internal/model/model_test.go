package model

import "testing"

func TestJemallocRound(t *testing.T) {
	cases := []struct{ in, want int }{
		{0, 16}, {1, 16}, {16, 16}, {17, 32}, {32, 32},
		{33, 48}, {48, 48}, {49, 64}, {127, 128}, {128, 128},
		{129, 160}, {256, 256}, {257, 320}, {512, 512}, {513, 640},
		{1024, 1024}, {1025, 1280}, {4096, 4096}, {4097, 5120},
		{8192, 8192}, {8193, 10240}, {12288, 12288}, {12289, 16384},
		{14000, 16384}, {16384, 16384}, {16385, 20480},
	}
	for _, c := range cases {
		if got := JemallocRound(c.in); got != c.want {
			t.Errorf("JemallocRound(%d) = %d, want %d", c.in, got, c.want)
		}
	}
	// table must be strictly ascending and start at 16
	prev := 0
	for _, sc := range JemallocSizeClasses {
		if sc <= prev {
			t.Fatalf("size class table not strictly increasing at %d", sc)
		}
		prev = sc
	}
}

// TestJemallocTableInvariants locks the documented jemalloc 5.x structure:
// minimum 16-byte class, four classes per doubling, small classes below four
// pages, large classes that are exact page multiples.
func TestJemallocTableInvariants(t *testing.T) {
	tab := JemallocSizeClasses
	if tab[0] != 16 {
		t.Fatalf("first class = %d, want 16", tab[0])
	}
	// documented head of the small-class sequence
	wantHead := []int{16, 32, 48, 64, 80, 96, 112, 128}
	for i, w := range wantHead {
		if tab[i] != w {
			t.Fatalf("class[%d]=%d want %d", i, tab[i], w)
		}
	}
	// every large class is a whole multiple of the 4 KiB page
	enteredLarge := false
	for _, sc := range tab {
		if sc >= JemallocLargeMinClass {
			enteredLarge = true
			if sc%JemallocPageSize != 0 {
				t.Errorf("large class %d not a page multiple", sc)
			}
		} else {
			if sc > JemallocSmallMaxClass {
				t.Errorf("class %d in the small/large gap", sc)
			}
		}
	}
	if !enteredLarge {
		t.Fatal("no large classes present")
	}
	// rounding never returns less than the request
	for n := 1; n <= 20000; n++ {
		if r := JemallocRound(n); r < n {
			t.Fatalf("round(%d)=%d < request", n, r)
		}
	}
}

func TestSDS(t *testing.T) {
	// type 5: hdr1 + len + 1
	if got := SdsRawBytes(10); got != 1+10+1 {
		t.Errorf("sds5 raw = %d", got)
	}
	// len 31 still type 5; 32 switches to type 8 (hdr 3)
	if SdsRawBytes(31) != 1+31+1 {
		t.Errorf("sds boundary 31: %d", SdsRawBytes(31))
	}
	if SdsRawBytes(32) != 3+32+1 {
		t.Errorf("sds boundary 32: %d", SdsRawBytes(32))
	}
	if SdsRawBytes(255) != 3+255+1 {
		t.Errorf("sds boundary 255: %d", SdsRawBytes(255))
	}
	if SdsRawBytes(256) != 5+256+1 {
		t.Errorf("sds boundary 256: %d", SdsRawBytes(256))
	}
	// empty string upgrades to type 8
	if SdsRawBytes(0) != 3+0+1 {
		t.Errorf("empty sds: %d", SdsRawBytes(0))
	}
	// rounding: 12-byte content -> raw 14 -> usable 16
	if SdsUsable(12) != 16 {
		t.Errorf("sds usable: %d", SdsUsable(12))
	}
}

func TestListpackEntry(t *testing.T) {
	// integer 0..127: 1 byte payload + 1 backlen = 2
	if got := LpEntrySize([]byte("0")); got != 2 {
		t.Errorf("int 0 entry = %d, want 2", got)
	}
	if got := LpEntrySize([]byte("127")); got != 2 {
		t.Errorf("int 127 entry = %d, want 2", got)
	}
	// 13-bit int: 2 + 1 backlen = 3
	if got := LpEntrySize([]byte("128")); got != 3 {
		t.Errorf("int 128 entry = %d, want 3", got)
	}
	if got := LpEntrySize([]byte("-4096")); got != 3 {
		t.Errorf("int -4096 entry = %d, want 3", got)
	}
	// 16-bit: 3+1
	if got := LpEntrySize([]byte("32767")); got != 4 {
		t.Errorf("int 32767 = %d want 4", got)
	}
	// 64-bit: 9 payload + 1 backlen
	if got := LpEntrySize([]byte("9223372036854775807")); got != 10 {
		t.Errorf("max int64 = %d want 10", got)
	}
	// short string len 10: 1 marker + 10 + 1 backlen = 12
	if got := LpEntrySize([]byte("hello12345")); got != 12 {
		t.Errorf("short str = %d want 12", got)
	}
	// 64-byte string crosses into 12-bit marker: 2 + 64 + 1 = 67
	long := make([]byte, 64)
	for i := range long {
		long[i] = 'x'
	}
	if got := LpEntrySize(long); got != 67 {
		t.Errorf("64-byte str = %d want 67", got)
	}
	// 128-byte entry payload (2+128=130) -> 5-byte backlen => 135
	long128 := make([]byte, 128)
	for i := range long128 {
		long128[i] = 'y'
	}
	if got := LpEntrySize(long128); got != 2+128+5 {
		t.Errorf("128-byte str = %d want 135", got)
	}
	// leading zero is NOT a canonical integer -> treated as string
	if _, ok := tryParseInt([]byte("01")); ok {
		t.Error("01 must not parse as int")
	}
	if _, ok := tryParseInt([]byte("-0")); ok {
		t.Error("-0 must not parse as int")
	}
}

func TestIntsetWidth(t *testing.T) {
	if IntsetEncodingWidth(0) != 2 || IntsetEncodingWidth(-32768) != 2 || IntsetEncodingWidth(32767) != 2 {
		t.Error("int16 range wrong")
	}
	if IntsetEncodingWidth(32768) != 4 || IntsetEncodingWidth(-2147483648) != 4 {
		t.Error("int32 range wrong")
	}
	if IntsetEncodingWidth(2147483648) != 8 {
		t.Error("int64 range wrong")
	}
	if IntsetRawBytes(10, 2) != 8+20 {
		t.Error("intset raw size wrong")
	}
}

func TestStringEncodings(t *testing.T) {
	// shared integer 42 -> no per-key allocation
	b := SizeStringValue([]byte("42"))
	if !b.Shared || b.Total != 0 {
		t.Errorf("shared int: %+v", b)
	}
	// non-shared integer 12345 -> robj only
	b = SizeStringValue([]byte("12345"))
	if b.Encoding != EncInt || b.Shared || b.Total != JemallocRound(16) {
		t.Errorf("nonshared int: %+v", b)
	}
	// 10-byte text -> embstr single block round(16 + (1+10+1)=28)
	b = SizeStringValue([]byte("hello12345"))
	if b.Encoding != EncEmbstr || b.Total != JemallocRound(16+12) {
		t.Errorf("embstr: %+v", b)
	}
	// 44-byte content is the last embstr; 45 goes raw
	b44 := SizeStringValue(make([]byte, 44))
	b45 := SizeStringValue(make([]byte, 45))
	if b44.Encoding != EncEmbstr || b45.Encoding != EncRaw {
		t.Errorf("embstr boundary: %v %v", b44.Encoding, b45.Encoding)
	}
	// raw = separate robj (16->16 class) + SDS block
	want := JemallocRound(16) + SdsUsable(45)
	if b45.Total != want {
		t.Errorf("raw total %d want %d", b45.Total, want)
	}
}

func TestHashConversion(t *testing.T) {
	th := DefaultThresholds()
	fields := make([][]byte, 512)
	values := make([][]byte, 512)
	for i := range fields {
		fields[i] = []byte("f")
		values[i] = []byte("v")
	}
	r := SizeHash(fields, values, th)
	if r.Encoding != EncListpack {
		t.Errorf("512 small fields should stay listpack, got %v", r.Encoding)
	}
	fields = append(fields, []byte("f"))
	values = append(values, []byte("v"))
	r = SizeHash(fields, values, th)
	if r.Encoding != EncDict || r.ConvertReason != "entries" {
		t.Errorf("513 fields must convert to dict, got %v/%s", r.Encoding, r.ConvertReason)
	}
	// one long value at low count converts via value line
	f := [][]byte{[]byte("f"), []byte("g")}
	v := [][]byte{make([]byte, 65), []byte("v")}
	r = SizeHash(f, v, th)
	if r.Encoding != EncDict || r.ConvertReason != "value" {
		t.Errorf("long value must convert via value line, got %v/%s", r.Encoding, r.ConvertReason)
	}
}

func TestSetEncodings(t *testing.T) {
	th := DefaultThresholds()
	// all ints, under 512 -> intset
	var mem [][]byte
	for i := 0; i < 100; i++ {
		mem = append(mem, []byte(itoaTest(i)))
	}
	r := SizeSet(mem, th)
	if r.Encoding != EncIntset {
		t.Errorf("want intset got %v", r.Encoding)
	}
	// 600 ints: intset limit (512) is above the listpack line (128), so a
	// pure-integer set jumps straight from intset to dict.
	mem = nil
	for i := 0; i < 600; i++ {
		mem = append(mem, []byte(itoaTest(i)))
	}
	r = SizeSet(mem, th)
	if r.Encoding != EncDict {
		t.Errorf("600 ints must jump intset->dict, got %v", r.Encoding)
	}
	// one non-integer member among 11 small members -> listpack
	mem = append(mem[:10], []byte("abc"))
	r = SizeSet(mem, th)
	if r.Encoding != EncListpack {
		t.Errorf("mixed small want listpack got %v", r.Encoding)
	}
}

func TestZSetPackedBoundary(t *testing.T) {
	th := DefaultThresholds()
	mem := make([][]byte, 128)
	scores := make([][]byte, 128)
	for i := range mem {
		mem[i] = []byte("m")
		scores[i] = []byte("1.5")
	}
	r := SizeZSet(mem, scores, th)
	if r.Encoding != EncListpack {
		t.Errorf("128 short members want listpack got %v", r.Encoding)
	}
	mem = append(mem, []byte("m"))
	scores = append(scores, []byte("1.5"))
	r = SizeZSet(mem, scores, th)
	if r.Encoding != EncSkipList {
		t.Errorf("129 members want skiplist got %v", r.Encoding)
	}
}

func TestMonotonicFatCost(t *testing.T) {
	// A fat hash must cost strictly more than the same content packed.
	th := DefaultThresholds()
	fields := make([][]byte, 520)
	values := make([][]byte, 520)
	for i := range fields {
		fields[i] = []byte("fieldname")
		values[i] = []byte("value")
	}
	fat := SizeHash(fields, values, th)
	wide := th
	wide.HashMaxListpackEntries = 1024
	packed := SizeHash(fields, values, wide)
	if fat.Encoding != EncDict || packed.Encoding != EncListpack {
		t.Fatalf("setup wrong: %v %v", fat.Encoding, packed.Encoding)
	}
	if fat.Total <= packed.Total {
		t.Errorf("fat hash %d <= packed %d", fat.Total, packed.Total)
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
