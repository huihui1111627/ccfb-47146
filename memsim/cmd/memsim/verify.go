package main

import (
	"fmt"
	"math/rand/v2"

	"memsim/internal/analyze"
	"memsim/internal/model"
	"memsim/internal/sim"
)

// runVerify is the acceptance gate (requirement: <=2% error between the
// analytical estimator and the block-by-block allocation simulator).
//
// Both totals are produced in one streaming pass over the full export, so
// memory stays flat regardless of population:
//
//	analytical  - model.SizeKey per key, the shipped estimator
//	simulation  - sim.FootprintKey per key, an independent construction path
//	              that emits every allocation block and rounds it separately
//	naive       - sum of key + member/value text lengths (rough estimate)
func runVerify(fullPath, samplePath string, popOverride int, seed uint64) error {
	th := model.DefaultThresholds()
	rng := rand.New(rand.NewPCG(seed, seed^0x1234abcd))

	var analyticTotal, naiveTotal, simTotal, simRaw int64
	var ttlCount, population int64
	type typeTotals struct{ analytic, sim int64 }
	byType := map[model.ValueType]*typeTotals{}

	f, err := openMaybeGzip(fullPath)
	if err != nil {
		return fmt.Errorf("open full export: %w", err)
	}
	err = analyze.LoadJSONL(f, func(km model.KeyMeta) error {
		kc := model.SizeKey(km, th)
		fp := sim.FootprintKey(km, th, rng)

		analyticTotal += int64(kc.Total)
		naiveTotal += int64(kc.NaiveBytes)
		simTotal += fp.Bytes
		simRaw += fp.RawBytes
		if km.TTL > 0 {
			ttlCount++
		}
		population++
		t, ok := byType[km.Type]
		if !ok {
			t = &typeTotals{}
			byType[km.Type] = t
		}
		t.analytic += int64(kc.Total)
		t.sim += fp.Bytes
		return nil
	})
	f.Close()
	if err != nil {
		return err
	}
	dbOver := int64(model.MainDBOverhead(int(population), int(ttlCount)))
	analyticTotal += dbOver
	simTotal += dbOver

	// Sampling extrapolation from the separate sample export.
	sf, err := openMaybeGzip(samplePath)
	if err != nil {
		return fmt.Errorf("open sample export: %w", err)
	}
	var sampleBytes, sampleNaive int64
	sampleN := 0
	err = analyze.LoadJSONL(sf, func(km model.KeyMeta) error {
		kc := model.SizeKey(km, th)
		sampleBytes += int64(kc.Total)
		sampleNaive += int64(kc.NaiveBytes)
		sampleN++
		return nil
	})
	sf.Close()
	if err != nil {
		return err
	}
	pop := int(population)
	if popOverride > 0 {
		pop = popOverride
	}
	extrapolated := int64(float64(sampleBytes) / float64(sampleN) * float64(pop))
	extrapNaive := int64(float64(sampleNaive) / float64(sampleN) * float64(pop))

	pct := func(a, b int64) float64 {
		if b == 0 {
			return 0
		}
		diff := a - b
		if diff < 0 {
			diff = -diff
		}
		return float64(diff) / float64(b) * 100
	}

	fmt.Println("=== 验收：分析式估算 vs 逐块分配仿真（两条独立代码路径）===")
	fmt.Printf("population            : %d keys (%d with TTL)\n", population, ttlCount)
	fmt.Printf("analytical total      : %14s (%d bytes)\n", humanBytes(analyticTotal), analyticTotal)
	fmt.Printf("simulator total       : %14s (%d bytes)\n", humanBytes(simTotal), simTotal)
	fmt.Printf("  of which raw (no rounding): %s, allocator slack: %s (%.2f%%)\n",
		humanBytes(simRaw), humanBytes(simTotal-simRaw),
		float64(simTotal-simRaw)/float64(simTotal)*100)
	fmt.Printf("difference            : %.4f%% (limit 2.0000%%)\n", pct(analyticTotal, simTotal))
	fmt.Println()
	fmt.Println("per type:")
	for vt := model.TypeString; vt <= model.TypeZSet; vt++ {
		t, ok := byType[vt]
		if !ok {
			fmt.Printf("  %-7s (no keys)\n", vt)
			continue
		}
		fmt.Printf("  %-7s analytic=%12s  sim=%12s  diff=%6.3f%%\n",
			vt, humanBytes(t.analytic), humanBytes(t.sim), pct(t.analytic, t.sim))
	}
	fmt.Println()
	fmt.Println("=== 抽样推算 ===")
	fmt.Printf("sample size           : %d keys\n", sampleN)
	fmt.Printf("extrapolated total    : %14s\n", humanBytes(extrapolated))
	fmt.Printf("vs full analytical    : %.4f%% (sampling error, not model error)\n",
		pct(extrapolated, analyticTotal))
	fmt.Println()
	fmt.Println("=== 粗算对比（只按键值长度相加）===")
	fmt.Printf("naive total           : %14s\n", humanBytes(naiveTotal))
	fmt.Printf("real/naive factor     : %.3fx (粗算低估 %5.2f%%)\n",
		float64(analyticTotal)/float64(naiveTotal),
		(1-float64(naiveTotal)/float64(analyticTotal))*100)
	fmt.Printf("naive extrapolated    : %14s (real %s)\n",
		humanBytes(extrapNaive), humanBytes(extrapolated))

	maxErr := pct(analyticTotal, simTotal)
	if maxErr > 2.0 {
		return fmt.Errorf("ACCEPTANCE FAILED: model vs simulator error %.4f%% exceeds 2%%", maxErr)
	}
	fmt.Println("\nACCEPTANCE PASSED: error within 2%")
	return nil
}
