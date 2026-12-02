// Package web serves the memsim dashboard: encoding distribution, boundary
// key lists, and before/after memory comparisons for threshold and split
// scenarios. It is a single self-contained page (no external assets).
package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
)

//go:embed static/index.html
var staticFS embed.FS

// ReportFile mirrors the analyze command output envelope.
type ReportFile struct {
	Report struct {
		SampleKeys int   `json:"sample_keys"`
		TotalBytes int64 `json:"total_bytes"`
		NaiveBytes int64 `json:"naive_bytes"`
		ByAgg      []struct {
			Type     int   `json:"type"`
			Encoding int   `json:"encoding"`
			Keys     int   `json:"keys"`
			Bytes    int64 `json:"bytes"`
			Naive    int64 `json:"naive_bytes"`
		} `json:"by_agg"`
		OverLines []Row `json:"over_lines"`
		UnderNear []Row `json:"under_near"`
	} `json:"report"`
	ThresholdScenarios []Scenario `json:"threshold_scenarios"`
	SplitPlans         []Split    `json:"split_plans"`
}

// Row is one boundary key record.
type Row struct {
	Key      string  `json:"key"`
	Type     int     `json:"type"`
	Encoding int     `json:"encoding"`
	Count    int     `json:"count"`
	Bytes    int     `json:"bytes"`
	Naive    int     `json:"naive"`
	Ratio    float64 `json:"ratio"`
	Boundary int     `json:"boundary"`
	Reason   string  `json:"reason"`
	TTL      bool    `json:"ttl"`
}

// Scenario / Split are the what-if result rows.
type Scenario struct {
	Name         string  `json:"name"`
	KeysAffected int     `json:"keys_affected"`
	BytesBefore  int64   `json:"bytes_before"`
	BytesAfter   int64   `json:"bytes_after"`
	Saved        int64   `json:"saved"`
	SavedPct     float64 `json:"saved_pct"`
	OpCost       float64 `json:"op_cost"`
}

type Split struct {
	Shards       int     `json:"shards"`
	BytesBefore  int64   `json:"bytes_before"`
	BytesAfter   int64   `json:"bytes_after"`
	Saved        int64   `json:"saved"`
	SavedPct     float64 `json:"saved_pct"`
	OpCost       float64 `json:"op_cost"`
	ShardMaxSize int     `json:"shard_max_size"`
}

// Serve starts the HTTP dashboard.
func Serve(addr, reportPath string) error {
	data, err := os.ReadFile(reportPath)
	if err != nil {
		return fmt.Errorf("read report %s: %v", reportPath, err)
	}
	var rf ReportFile
	if err := json.Unmarshal(data, &rf); err != nil {
		return fmt.Errorf("parse report: %w", err)
	}
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/report", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
	fmt.Printf("dashboard listening on http://localhost%s (report: %s)\n", addr, reportPath)
	return http.ListenAndServe(addr, mux)
}
