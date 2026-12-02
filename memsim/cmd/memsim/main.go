// Command memsim is the Redis memory extrapolation toolkit CLI.
//
// Subcommands:
//
//	generate  build a synthetic 10M-key export (sample + full streams)
//	analyze   size a sample export, list boundary keys, run what-if scenarios
//	simulate  replay a stateful allocation simulation over the full export
//	verify    acceptance check: analytical extrapolation vs per-key
//	          simulation vs naive length sum, error must be <= 2%
//	table     print per-type/per-encoding single-key byte tables
//	serve     start the web dashboard
package main

import (
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"memsim/internal/analyze"
	"memsim/internal/gen"
	"memsim/internal/model"
	"memsim/internal/sim"
	"memsim/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "generate":
		err = cmdGenerate(args)
	case "analyze":
		err = cmdAnalyze(args)
	case "simulate":
		err = cmdSimulate(args)
	case "verify":
		err = cmdVerify(args)
	case "table":
		err = cmdTable(args)
	case "serve":
		err = cmdServe(args)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `memsim — Redis 7.2 memory extrapolation simulator

usage: memsim <command> [flags]
  generate  build synthetic keyspace exports
  analyze   size sample, boundary keys, threshold/shard what-ifs
  simulate  stateful allocation replay (one-way encoding demo)
  verify    acceptance: analytical vs simulation vs naive (<=2% error)
  table     per-type per-encoding single-key byte tables
  serve     web dashboard
`)
}

func cmdGenerate(args []string) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	out := fs.String("out", "data/sample.jsonl", "sampled export path")
	full := fs.String("full", "data/full.jsonl", "full keyspace export path (empty to skip)")
	keys := fs.Int("keys", 10_000_000, "total keys to generate")
	rate := fs.Float64("rate", 0.02, "sampling rate")
	seed := fs.Uint64("seed", 20261203, "RNG seed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := os.MkdirAll(parentDir(*out), 0o755); err != nil {
		return err
	}
	w, err := os.Create(*out)
	if err != nil {
		return err
	}
	defer w.Close()
	var fullW *os.File
	var fullOut io.Writer
	if *full != "" {
		if err := os.MkdirAll(parentDir(*full), 0o755); err != nil {
			return err
		}
		fullW, err = os.Create(*full)
		if err != nil {
			return err
		}
		defer fullW.Close()
		if strings.HasSuffix(*full, ".gz") {
			gz := gzip.NewWriter(fullW)
			defer gz.Close()
			fullOut = gz
		} else {
			fullOut = fullW
		}
	}
	o := gen.DefaultOptions()
	o.TotalKeys = *keys
	o.SampleRate = *rate
	o.Seed = *seed
	g := gen.NewGenerator(w, fullOut, o)
	start := time.Now()
	st, err := g.Run()
	if err != nil {
		return err
	}
	fmt.Printf("generated %d keys (%d sampled, %d with TTL) in %s\n",
		st.TotalKeys, st.SampledKeys, st.TTLKeys, time.Since(start).Round(time.Millisecond))
	for t, n := range st.ByType {
		fmt.Printf("  %-7s %d\n", t, n)
	}
	return nil
}

func cmdAnalyze(args []string) error {
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	in := fs.String("in", "data/sample.jsonl", "sample export")
	report := fs.String("report", "data/analyze.json", "JSON report output")
	retain := fs.Int("retain", 500, "max boundary rows retained per list")
	if err := fs.Parse(args); err != nil {
		return err
	}
	th := model.DefaultThresholds()

	// Pass 1: aggregate distributions and retain bounded boundary rows.
	az := analyze.NewAnalyzer(th, *retain)
	if err := replay(*in, func(km model.KeyMeta) error { az.Add(km); return nil }); err != nil {
		return err
	}
	rep := az.Finalize()

	// Pass 2: every what-if scenario, streamed with O(scenarios) state.
	ev := analyze.NewStreamingEvaluator(th)
	if err := replay(*in, func(km model.KeyMeta) error { ev.Add(km); return nil }); err != nil {
		return err
	}
	scan := ev.Scenarios()
	splits := ev.Splits()

	out := struct {
		Report    analyze.Report           `json:"report"`
		Scenarios []analyze.ScenarioResult `json:"threshold_scenarios"`
		Splits    []analyze.SplitPlan      `json:"split_plans"`
	}{rep, scan, splits}
	f, err := os.Create(*report)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return err
	}
	f.Close()
	fmt.Printf("sample keys=%d actual=%s naive=%s ratio=%.3fx\n",
		rep.SampleKeys, humanBytes(rep.TotalBytes), humanBytes(rep.NaiveBytes),
		float64(rep.TotalBytes)/float64(rep.NaiveBytes))
	fmt.Println("encoding distribution:")
	for _, a := range rep.ByAgg {
		fmt.Printf("  %-7s %-10s keys=%6d bytes=%s\n", a.Type, a.Encoding, a.Keys, humanBytes(a.Bytes))
	}
	fmt.Printf("over-line keys: %d, near-under keys: %d\n", len(rep.OverLines), len(rep.UnderNear))
	fmt.Println("top threshold scenarios (by saved bytes):")
	for _, sc := range topScenarios(scan, 5) {
		fmt.Printf("  %-22s save=%8s (%5.2f%%) opcost=%.2fx affected=%d\n",
			sc.Name, humanBytes(sc.Saved), sc.SavedPct, sc.OpCost, sc.KeysAffected)
	}
	fmt.Println("split plans:")
	for _, sp := range splits {
		fmt.Printf("  shards=%2d save=%8s (%5.2f%%) opcost=%.2fx maxshard=%d\n",
			sp.Shards, humanBytes(sp.Saved), sp.SavedPct, sp.OpCost, sp.ShardMaxSize)
	}
	return nil
}

func cmdSimulate(args []string) error {
	fs := flag.NewFlagSet("simulate", flag.ContinueOnError)
	keys := fs.Int("keys", 2000, "keys in the shrink-grow workload")
	seed := fs.Uint64("seed", 7, "RNG seed (skiplist levels)")
	asJSON := fs.Bool("json", false, "emit machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	th := model.DefaultThresholds()
	events := sim.BuildShrinkWorkload(*seed, *keys)
	s, st := sim.Replay(events, th, *seed)
	if *asJSON {
		out := struct {
			Keys       int             `json:"workload_keys"`
			Events     int             `json:"events"`
			Stats      sim.ReplayStats `json:"stats"`
			TotalBytes int64           `json:"total_bytes_after_rewrite"`
			LiveKeys   int             `json:"live_keys"`
		}{*keys, len(events), st, s.TotalBytes(), s.KeyCount()}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	fmt.Printf("workload: %d keys, %d events\n", *keys, len(events))
	fmt.Println("transitions observed:")
	for tr, n := range st.Transitions {
		fmt.Printf("  %s x%d\n", tr, n)
	}
	fmt.Printf("stuck fat keys after shrinking back: %d\n", st.StuckFatKeys)
	fmt.Printf("rewrite remedy: %d keys rewritten, %s reclaimed\n",
		st.Rewritten, humanBytes(st.ReclaimedBytes))
	fmt.Printf("simulator total now: %s, live keys=%d\n",
		humanBytes(s.TotalBytes()), s.KeyCount())
	return nil
}

func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	full := fs.String("full", "data/full.jsonl", "full keyspace export")
	sample := fs.String("sample", "data/sample.jsonl", "sampled export")
	pop := fs.Int("pop", 0, "override population (defaults to full export count)")
	seed := fs.Uint64("seed", 7, "RNG seed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runVerify(*full, *sample, *pop, *seed)
}

func cmdTable(args []string) error {
	fs := flag.NewFlagSet("table", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	printTables(os.Stdout)
	return nil
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "listen address")
	report := fs.String("report", "data/analyze.json", "analysis report JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return web.Serve(*addr, *report)
}

// replay streams an export through fn, transparently handling .gz files.
func replay(path string, fn func(model.KeyMeta) error) error {
	rc, err := openMaybeGzip(path)
	if err != nil {
		return err
	}
	defer rc.Close()
	return analyze.LoadJSONL(rc, fn)
}

// openMaybeGzip transparently opens .gz exports.
func openMaybeGzip(path string) (io.ReadCloser, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(fh)
		if err != nil {
			fh.Close()
			return nil, err
		}
		return &gzipCloser{gz, fh}, nil
	}
	return fh, nil
}

type gzipCloser struct {
	gz *gzip.Reader
	fh *os.File
}

func (g *gzipCloser) Read(p []byte) (int, error) { return g.gz.Read(p) }
func (g *gzipCloser) Close() error {
	g.gz.Close()
	return g.fh.Close()
}

func parentDir(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}

func humanBytes(n int64) string {
	const u = 1024
	if n < u {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(u), 0
	for x := n / u; x >= u; x /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.2f%ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func topScenarios(in []analyze.ScenarioResult, k int) []analyze.ScenarioResult {
	out := append([]analyze.ScenarioResult(nil), in...)
	// simple selection of k largest savings
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Saved > out[i].Saved {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	if k > len(out) {
		k = len(out)
	}
	return out[:k]
}
