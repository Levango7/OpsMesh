// p1eval recomputes the JOINT-P1-02 scorecard from persisted P1EvalRecord JSON
// using the single implementation in internal/aiops (ComputeP1Metrics). The
// evaluation lab must never hand-compute denominators; it writes records and
// asks this helper to aggregate them.
//
// Usage:
//
//	go run ./scripts/drill/p1eval --records <records.json> --out <metrics.json>
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/Levango7/OpsMesh/internal/aiops"
)

func main() {
	recordsPath := flag.String("records", "", "path to P1EvalRecord JSON array")
	outPath := flag.String("out", "", "path to write P1Metrics JSON (stdout when empty)")
	flag.Parse()
	if *recordsPath == "" {
		fmt.Fprintln(os.Stderr, "p1eval: --records is required")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*recordsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "p1eval: read records: %v\n", err)
		os.Exit(1)
	}
	var records []aiops.P1EvalRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		fmt.Fprintf(os.Stderr, "p1eval: decode records: %v\n", err)
		os.Exit(1)
	}
	metrics := aiops.ComputeP1Metrics(records)
	encoded, err := json.MarshalIndent(metrics, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "p1eval: encode metrics: %v\n", err)
		os.Exit(1)
	}
	encoded = append(encoded, '\n')
	if *outPath == "" {
		_, _ = os.Stdout.Write(encoded)
		return
	}
	if err := os.WriteFile(*outPath, encoded, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "p1eval: write metrics: %v\n", err)
		os.Exit(1)
	}
}
