// Package bench cung cấp bộ đo benchmark cho các ảnh mẫu trong example/.
// Mọi phép đo đều đi qua đúng pipeline thật: handler.Service.ServeHTTP
// (giải mã ảnh -> NormalizeToGrayPNG -> ocr.Engine -> JSON response).
package bench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"ocr-lambda-go/internal/handler"
	"ocr-lambda-go/internal/ocr"
)

// NumberWords là 10 từ chỉ số hợp lệ theo đặc tả nghiệp vụ.
var NumberWords = []string{
	"không", "một", "hai", "ba", "bốn",
	"năm", "sáu", "bảy", "tám", "chín",
}

// ExpectedPattern là regex kiểm tra định dạng chuẩn hóa của một nhãn/kết quả.
var ExpectedPattern = regexp.MustCompile(`^[0-9]{3}\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$`)

// Normalize chuẩn hóa văn bản: lowercase, trim, gộp mọi khoảng trắng thành 1 dấu cách.
func Normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// Levenshtein tính khoảng cách sửa đổi theo rune (Unicode-safe) giữa a và b.
func Levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}

	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := 0; j <= len(rb); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}

// CER tính Character Error Rate = Levenshtein(expected, got) / số rune của expected.
func CER(expected, got string) float64 {
	ref := []rune(expected)
	if len(ref) == 0 {
		if got == "" {
			return 0
		}
		return 1
	}
	return float64(Levenshtein(expected, got)) / float64(len(ref))
}

// Labels ánh xạ tên file ảnh -> văn bản ground truth đã chuẩn hóa.
type Labels map[string]string

// LoadLabels đọc file JSON dạng {"mau1.png": "936 không", ...}, chuẩn hóa và
// kiểm tra từng nhãn khớp ExpectedPattern.
func LoadLabels(path string) (Labels, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("không đọc được file nhãn %s: %w", path, err)
	}
	var decoded map[string]string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("JSON nhãn không hợp lệ (%s): %w", path, err)
	}
	if len(decoded) == 0 {
		return nil, fmt.Errorf("file nhãn %s rỗng", path)
	}

	labels := make(Labels, len(decoded))
	for name, text := range decoded {
		norm := Normalize(text)
		if !ExpectedPattern.MatchString(norm) {
			return nil, fmt.Errorf(
				"nhãn %q = %q không khớp định dạng ^[0-9]{3}\\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$",
				name, text,
			)
		}
		labels[name] = norm
	}
	return labels, nil
}

// Options cấu hình chạy benchmark.
type Options struct {
	Engine        ocr.Engine
	Lang          string
	PSM           int
	Mode          string
	OCRTimeout    time.Duration
	MaxImageBytes int
}

// Result là kết quả benchmark của một ảnh.
type Result struct {
	File          string  `json:"file"`
	Expected      string  `json:"expected"`
	Got           string  `json:"got_raw"`
	Normalized    string  `json:"got_normalized"`
	Exact         bool    `json:"exact"`
	Distance      int     `json:"distance"`
	CER           float64 `json:"cer"`
	LatencyMs     float64 `json:"latency_ms"`
	HTTPStatus    int     `json:"http_status"`
	Error         string  `json:"error,omitempty"`
	ProcessingMs  float64 `json:"processing_ms"`
	LineCount     int     `json:"line_count"`
	Digits        string  `json:"digits,omitempty"`
	Word          string  `json:"word,omitempty"`
	Confidence    float64 `json:"confidence,omitempty"`
	LowConfidence bool    `json:"low_confidence,omitempty"`
}

// Summary là tổng hợp toàn bộ benchmark.
type Summary struct {
	Total        int     `json:"total"`
	Exact        int     `json:"exact"`
	ExactRate    float64 `json:"exact_rate"`
	AvgDistance  float64 `json:"avg_distance"`
	AvgCER       float64 `json:"avg_cer"`
	AvgLatencyMs float64 `json:"avg_latency_ms"`
	MaxLatencyMs float64 `json:"max_latency_ms"`
}

// Report là kết quả đầy đủ của một lần chạy benchmark.
type Report struct {
	Engine     string   `json:"engine"`
	Lang       string   `json:"lang"`
	PSM        int      `json:"psm"`
	Mode       string   `json:"mode,omitempty"`
	Examples   string   `json:"examples_dir"`
	LabelsFile string   `json:"labels_file"`
	Results    []Result `json:"results"`
	Summary    Summary  `json:"summary"`
}

// RunExamples chạy toàn bộ ảnh được liệt kê trong labels theo đúng thứ tự tên file.
func RunExamples(examplesDir string, labels Labels, opts Options) (Report, error) {
	if opts.Engine == nil {
		return Report{}, fmt.Errorf("benchmark cần ocr.Engine")
	}
	if opts.OCRTimeout <= 0 {
		opts.OCRTimeout = 15 * time.Second
	}
	if opts.MaxImageBytes <= 0 {
		opts.MaxImageBytes = 4 * 1024 * 1024
	}

	report := Report{
		Engine:   opts.Engine.Name(),
		Lang:     opts.Lang,
		PSM:      opts.PSM,
		Mode:     strings.TrimSpace(opts.Mode),
		Examples: examplesDir,
	}

	svc := handler.NewService(handler.Config{
		MaxImageBytes: opts.MaxImageBytes,
		OCRTimeout:    opts.OCRTimeout,
	}, opts.Engine)

	names := make([]string, 0, len(labels))
	for name := range labels {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		expected := labels[name]
		res := Result{File: name, Expected: expected}

		raw, err := os.ReadFile(filepath.Join(examplesDir, name))
		if err != nil {
			res.Error = fmt.Sprintf("không đọc được ảnh: %v", err)
			res.Distance = Levenshtein(expected, "")
			res.CER = CER(expected, "")
			report.Results = append(report.Results, res)
			continue
		}

		endpoint := "/api/v1/ocr"
		q := url.Values{}
		if strings.TrimSpace(opts.Lang) != "" {
			q.Set("lang", strings.TrimSpace(opts.Lang))
		}
		if opts.PSM > 0 {
			q.Set("psm", strconv.Itoa(opts.PSM))
		}
		if strings.TrimSpace(opts.Mode) != "" {
			q.Set("mode", strings.TrimSpace(opts.Mode))
		}
		if encoded := q.Encode(); encoded != "" {
			endpoint += "?" + encoded
		}

		req := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "image/png")
		rec := httptest.NewRecorder()

		start := time.Now()
		svc.ServeHTTP(rec, req)
		elapsed := float64(time.Since(start).Microseconds()) / 1000.0
		res.LatencyMs = round2(elapsed)
		res.HTTPStatus = rec.Code

		if rec.Code != http.StatusOK {
			var errResp handler.ErrorResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
			if errResp.Error != "" {
				res.Error = fmt.Sprintf("HTTP %d: %s", rec.Code, errResp.Error)
			} else {
				res.Error = fmt.Sprintf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
			}
		} else {
			var parsed handler.OCRResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
				res.Error = fmt.Sprintf("không parse được JSON response: %v", err)
			} else {
				res.Got = parsed.FullText
				res.Normalized = Normalize(parsed.FullText)
				res.ProcessingMs = parsed.ProcessingMs
				res.LineCount = parsed.LineCount
				res.Digits = parsed.Digits
				res.Word = parsed.Word
				res.Confidence = parsed.Confidence
				res.LowConfidence = parsed.LowConfidence
			}
		}

		res.Exact = res.Error == "" && res.Normalized == expected
		res.Distance = Levenshtein(expected, res.Normalized)
		res.CER = CER(expected, res.Normalized)
		report.Results = append(report.Results, res)
	}

	report.Summary = summarize(report.Results)
	return report, nil
}

func summarize(results []Result) Summary {
	s := Summary{Total: len(results)}
	if len(results) == 0 {
		return s
	}
	var sumDist, sumCER, sumLat float64
	for _, r := range results {
		if r.Exact {
			s.Exact++
		}
		sumDist += float64(r.Distance)
		sumCER += r.CER
		sumLat += r.LatencyMs
		if r.LatencyMs > s.MaxLatencyMs {
			s.MaxLatencyMs = r.LatencyMs
		}
	}
	n := float64(len(results))
	s.ExactRate = round2(float64(s.Exact) * 100 / n)
	s.AvgDistance = round2(sumDist / n)
	s.AvgCER = round4(sumCER / n)
	s.AvgLatencyMs = round2(sumLat / n)
	s.MaxLatencyMs = round2(s.MaxLatencyMs)
	return s
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }
func round4(v float64) float64 { return float64(int64(v*10000+0.5)) / 10000 }
