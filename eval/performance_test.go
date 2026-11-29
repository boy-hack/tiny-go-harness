package eval

import "testing"

func TestSummarizePerfSamples(t *testing.T) {
	samples := []PerfSample{{DurationMs: 10, PeakRSSBytes: 100}, {DurationMs: 2, PeakRSSBytes: 300}, {DurationMs: 6, PeakRSSBytes: 200}}
	result := SummarizePerfSamples("case", "measurement", "boundary", 1, 2, 3, samples)
	if result.DurationMs.Median != 6 || result.DurationMs.Min != 2 || result.DurationMs.Max != 10 || result.DurationMs.P95 != 10 {
		t.Fatalf("duration = %#v", result.DurationMs)
	}
	if result.PeakRSSBytes.Median != 200 || len(result.Samples) != 3 {
		t.Fatalf("memory = %#v", result.PeakRSSBytes)
	}
}

func TestSummarizeEvenSamples(t *testing.T) {
	result := SummarizePerfSamples("case", "", "", 0, 0, 0, []PerfSample{{DurationMs: 10}, {DurationMs: 20}})
	if result.DurationMs.Median != 15 {
		t.Fatalf("median = %v", result.DurationMs.Median)
	}
}
