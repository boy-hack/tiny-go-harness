package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PerfEnvironment identifies the machine on which a performance sample ran.
type PerfEnvironment struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	GoVersion    string `json:"go_version"`
	LogicalCPUs  int    `json:"logical_cpus"`
	CPUModel     string `json:"cpu_model,omitempty"`
}

// PerfSample contains one unaggregated cold-process measurement.
type PerfSample struct {
	DurationMs     int64  `json:"duration_ms"`
	UserCPUMs      int64  `json:"user_cpu_ms"`
	SystemCPUMs    int64  `json:"system_cpu_ms"`
	HeapAllocBytes uint64 `json:"heap_alloc_bytes"`
	PeakRSSBytes   uint64 `json:"peak_rss_bytes,omitempty"`
	DeltaHeapBytes uint64 `json:"delta_heap_bytes"`
	Turns          int    `json:"turns"`
	ToolCalls      int    `json:"tool_calls"`
	ToolFailures   int    `json:"tool_failures"`
	HistoryTurns   int    `json:"history_turns"`
	ToolDurationMs int64  `json:"tool_duration_ms"`
	Compactions    int    `json:"compactions"`
}

// PerfStats summarizes raw samples without discarding their spread.
type PerfStats struct {
	Median float64 `json:"median"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	P95    float64 `json:"p95"`
}

// PerfResult records the measured user path and all raw process samples.
type PerfResult struct {
	Name           string       `json:"name"`
	Measures       string       `json:"measures"`
	TimingBoundary string       `json:"timing_boundary"`
	HistoryTurns   int          `json:"history_turns"`
	PlannedReads   int          `json:"planned_reads"`
	OutputBytes    int          `json:"output_bytes,omitempty"`
	DurationMs     PerfStats    `json:"duration_ms"`
	PeakRSSBytes   PerfStats    `json:"peak_rss_bytes"`
	HeapAllocBytes PerfStats    `json:"heap_alloc_bytes"`
	DeltaHeapBytes PerfStats    `json:"delta_heap_bytes"`
	ToolDurationMs PerfStats    `json:"tool_duration_ms"`
	Samples        []PerfSample `json:"samples"`
}

// PerfReport is emitted by the standalone benchmark worker orchestrator.
type PerfReport struct {
	StartedAt   time.Time       `json:"started_at"`
	DurationMs  int64           `json:"duration_ms"`
	Environment PerfEnvironment `json:"environment"`
	Attempts    int             `json:"attempts"`
	Results     []PerfResult    `json:"results"`
}

// CurrentPerfEnvironment captures facts needed to interpret timings.
func CurrentPerfEnvironment() PerfEnvironment {
	return PerfEnvironment{OS: runtime.GOOS, Architecture: runtime.GOARCH, GoVersion: runtime.Version(), LogicalCPUs: runtime.NumCPU(), CPUModel: cpuModel()}
}

func cpuModel() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "model name") {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					return strings.TrimSpace(parts[1])
				}
			}
		}
	}
	return strconv.Itoa(runtime.NumCPU()) + " logical CPUs"
}

// SummarizePerfSamples computes per-metric statistics and retains raw samples.
func SummarizePerfSamples(name, measures, boundary string, historyTurns, reads, outputBytes int, samples []PerfSample) PerfResult {
	result := PerfResult{Name: name, Measures: measures, TimingBoundary: boundary, HistoryTurns: historyTurns, PlannedReads: reads, OutputBytes: outputBytes, Samples: samples}
	result.DurationMs = perfStats(samples, func(sample PerfSample) float64 { return float64(sample.DurationMs) })
	result.PeakRSSBytes = perfStats(samples, func(sample PerfSample) float64 { return float64(sample.PeakRSSBytes) })
	result.HeapAllocBytes = perfStats(samples, func(sample PerfSample) float64 { return float64(sample.HeapAllocBytes) })
	result.DeltaHeapBytes = perfStats(samples, func(sample PerfSample) float64 { return float64(sample.DeltaHeapBytes) })
	result.ToolDurationMs = perfStats(samples, func(sample PerfSample) float64 { return float64(sample.ToolDurationMs) })
	return result
}

// WritePerfReport writes raw samples and aggregate statistics as one JSON document.
func WritePerfReport(path string, report PerfReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode performance report: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create performance report directory: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write performance report: %w", err)
	}
	return nil
}

func perfStats(samples []PerfSample, value func(PerfSample) float64) PerfStats {
	if len(samples) == 0 {
		return PerfStats{}
	}
	values := make([]float64, 0, len(samples))
	for _, sample := range samples {
		values = append(values, value(sample))
	}
	sort.Float64s(values)
	middle := len(values) / 2
	median := values[middle]
	if len(values)%2 == 0 {
		median = (values[middle-1] + values[middle]) / 2
	}
	index := int(float64(len(values))*0.95 + 0.999999)
	if index > len(values)-1 {
		index = len(values) - 1
	}
	return PerfStats{Median: median, Min: values[0], Max: values[len(values)-1], P95: values[index]}
}
