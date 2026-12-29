package ocr_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ocr-lambda-go/internal/bench"
	"ocr-lambda-go/internal/ocr"
)

func TestNormalizeAndMetrics(t *testing.T) {
	got := bench.Normalize("  936   KHÔNG \n")
	if got != "936 không" {
		t.Fatalf("Normalize = %q, muốn %q", got, "936 không")
	}

	cases := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"abc", "", 3},
		{"", "abc", 3},
		{"936 không", "936 không", 0},
		{"936 không", "", 9},
		{"161 chín", "161 chin", 1},
		{"kitten", "sitting", 3},
		{"một", "môt", 1},
	}
	for _, tc := range cases {
		if d := bench.Levenshtein(tc.a, tc.b); d != tc.want {
			t.Errorf("Levenshtein(%q, %q) = %d, muốn %d", tc.a, tc.b, d, tc.want)
		}
	}

	if cer := bench.CER("936 không", "936 không"); cer != 0 {
		t.Errorf("CER khớp hoàn toàn = %v, muốn 0", cer)
	}
	if cer := bench.CER("936 không", ""); cer != 1 {
		t.Errorf("CER rỗng = %v, muốn 1", cer)
	}
	// "161 chín" có 8 rune; "161 chin" khác 1 rune -> CER = 1/8.
	if cer := bench.CER("161 chín", "161 chin"); cer != 0.125 {
		t.Errorf("CER = %v, muốn 0.125", cer)
	}
}

func TestExamplesLabelsValid(t *testing.T) {
	labelsPath := filepath.Join("..", "..", "example", "labels.json")
	labels, err := bench.LoadLabels(labelsPath)
	if err != nil {
		t.Fatalf("LoadLabels(%s): %v", labelsPath, err)
	}
	if len(labels) < 5 {
		t.Fatalf("cần đủ 5 ảnh mẫu, labels.json chỉ có %d", len(labels))
	}
	for name := range labels {
		imgPath := filepath.Join("..", "..", "example", name)
		if _, err := os.Stat(imgPath); err != nil {
			t.Errorf("nhãn cho %s nhưng không tìm thấy ảnh: %v", name, err)
		}
	}
}

// TestExamples chạy đúng pipeline thật (preprocess + Tesseract CLI) trên toàn bộ
// ảnh mẫu trong example/ và in Exact Match, khoảng cách Levenshtein/CER, thời gian.
//
//	chạy nhanh: go test ./internal/ocr -run '^TestExamples$' -v
//
// Đặt OCR_BENCH_STRICT=1 để test thất bại nếu chưa đạt 5/5 Exact Match.
func TestExamples(t *testing.T) {
	engine := ocr.NewTesseractCLIEngineFromEnv()
	if engine.BinaryPath == "" {
		t.Skip("Tesseract chưa được cài đặt trên máy (bỏ qua benchmark ảnh mẫu)")
	}

	examplesDir := filepath.Join("..", "..", "example")
	labelsPath := filepath.Join(examplesDir, "labels.json")
	labels, err := bench.LoadLabels(labelsPath)
	if err != nil {
		t.Fatalf("LoadLabels: %v", err)
	}

	lang := strings.TrimSpace(os.Getenv("TESSERACT_LANG"))
	if lang == "" {
		lang = engine.DefaultLang
	}
	psm := engine.DefaultPSM

	report, err := bench.RunExamples(examplesDir, labels, bench.Options{
		Engine: engine,
		Lang:   lang,
		PSM:    psm,
	})
	if err != nil {
		t.Fatalf("RunExamples: %v", err)
	}

	t.Logf("Engine=%s Lang=%s PSM=%d", report.Engine, report.Lang, report.PSM)
	for _, r := range report.Results {
		got := r.Normalized
		if got == "" {
			got = "(rỗng)"
		}
		t.Logf("%-10s exact=%-5v dist=%2d CER=%.4f latency=%.2fms expected=%q got=%q",
			r.File, r.Exact, r.Distance, r.CER, r.LatencyMs, r.Expected, got)
		if r.Error != "" {
			t.Logf("  error: %s", r.Error)
		}
	}
	s := report.Summary
	t.Logf("Tổng kết: Exact %d/%d (%.2f%%) | Avg Dist %.2f | Avg CER %.4f | Avg Latency %.2f ms",
		s.Exact, s.Total, s.ExactRate, s.AvgDistance, s.AvgCER, s.AvgLatencyMs)

	if os.Getenv("OCR_BENCH_STRICT") == "1" && s.Exact != s.Total {
		t.Fatalf("OCR_BENCH_STRICT=1 nhưng chỉ đạt Exact %d/%d", s.Exact, s.Total)
	}
}
