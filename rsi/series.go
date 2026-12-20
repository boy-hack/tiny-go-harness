package rsi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Point is one sample on the training chart.
type Point struct {
	Step      int     `json:"step"`
	Kind      string  `json:"kind"`
	Task      string  `json:"task,omitempty"`
	Dev       float64 `json:"dev"`
	Elite     float64 `json:"elite"`
	HasElite  bool    `json:"hasElite"`
	Protected float64 `json:"protected"`
	Grad      float64 `json:"grad"`
	Span      string  `json:"span,omitempty"`
	Class     string  `json:"class,omitempty"`
	Action    string  `json:"action,omitempty"`
	Branch    string  `json:"branch,omitempty"`
	Residual  string  `json:"residual,omitempty"`
}

// Series appends training points and rewrites train.html.
type Series struct {
	dir    string
	points []Point
}

// OpenSeries loads series.jsonl from dir, creating the directory when needed.
func OpenSeries(dir string) (*Series, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	series := &Series{dir: dir}
	raw, err := os.ReadFile(series.path())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return series, nil
	}
	for _, line := range strings.Split(text, "\n") {
		var point Point
		if err := json.Unmarshal([]byte(line), &point); err != nil {
			return nil, err
		}
		series.points = append(series.points, point)
	}
	return series, nil
}

// Append writes one point and refreshes the chart. running keeps the page refreshing.
func (s *Series) Append(point Point, running bool) error {
	s.points = append(s.points, point)
	file, err := os.OpenFile(s.path(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	encode := json.NewEncoder(file)
	err = encode.Encode(point)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return s.Render(running)
}

// Render rewrites train.html from the points recorded so far.
func (s *Series) Render(running bool) error {
	raw, err := json.Marshal(s.points)
	if err != nil {
		return err
	}
	refresh := ""
	if running {
		refresh = `<meta http-equiv="refresh" content="2">`
	}
	document := strings.Replace(pageTemplate, "__SERIES_JSON__", string(raw), 1)
	document = strings.Replace(document, "__REFRESH__", refresh, 1)
	return os.WriteFile(filepath.Join(s.dir, "train.html"), []byte(document), 0o644)
}

func (s *Series) path() string {
	return filepath.Join(s.dir, "series.jsonl")
}
