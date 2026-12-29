// Command ocr-bench đo chất lượng OCR trên bộ ảnh mẫu (mặc định example/*.png)
// bằng đúng pipeline thật của service: HTTP handler -> tiền xử lý -> Tesseract.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"ocr-lambda-go/internal/bench"
	"ocr-lambda-go/internal/ocr"
)

func main() {
	examplesDir := flag.String("examples", "example", "thư mục chứa ảnh mẫu và labels.json")
	labelsPath := flag.String("labels", "", "đường dẫn labels.json (mặc định <examples>/labels.json)")
	lang := flag.String("lang", "", "mã ngôn ngữ Tesseract (mặc định theo TESSERACT_LANG hoặc engine)")
	psm := flag.Int("psm", 0, "PSM Tesseract (mặc định theo TESSERACT_PSM hoặc engine)")
	mode := flag.String("mode", "", "chế độ OCR: auto, constrained, raw (mặc định theo OCR_MODE hoặc auto)")
	timeout := flag.Duration("timeout", 15*time.Second, "timeout OCR cho mỗi ảnh")
	asJSON := flag.Bool("json", false, "xuất kết quả dạng JSON")
	minExact := flag.Int("min-exact", -1, "nếu >= 0, trả mã lỗi 1 khi số ảnh Exact Match < ngưỡng này")
	flag.Parse()

	if *labelsPath == "" {
		*labelsPath = filepath.Join(*examplesDir, "labels.json")
	}

	engine := ocr.NewTesseractCLIEngineFromEnv()
	if engine.BinaryPath == "" {
		fmt.Fprintln(os.Stderr, "LỖI: không tìm thấy tesseract. Cài Tesseract hoặc đặt TESSERACT_CMD.")
		os.Exit(2)
	}

	effectiveLang := strings.TrimSpace(*lang)
	if effectiveLang == "" {
		effectiveLang = engine.DefaultLang
	}
	effectivePSM := *psm
	if effectivePSM <= 0 {
		effectivePSM = engine.DefaultPSM
	}

	labels, err := bench.LoadLabels(*labelsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "LỖI: %v\n", err)
		os.Exit(2)
	}

	report, err := bench.RunExamples(*examplesDir, labels, bench.Options{
		Engine:     engine,
		Lang:       effectiveLang,
		PSM:        effectivePSM,
		Mode:       strings.TrimSpace(*mode),
		OCRTimeout: *timeout,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "LỖI: %v\n", err)
		os.Exit(2)
	}
	report.LabelsFile = *labelsPath

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(os.Stderr, "LỖI: %v\n", err)
			os.Exit(2)
		}
	} else {
		printTextReport(report)
	}

	if *minExact >= 0 && report.Summary.Exact < *minExact {
		os.Exit(1)
	}
}

func printTextReport(r bench.Report) {
	effectiveMode := r.Mode
	if effectiveMode == "" {
		effectiveMode = "auto"
	}
	fmt.Println("== Benchmark ảnh mẫu OCR ==")
	fmt.Printf("Engine: %s | Lang: %s | PSM: %d | Mode: %s\n", r.Engine, r.Lang, r.PSM, effectiveMode)
	fmt.Printf("Examples: %s | Labels: %s\n\n", r.Examples, r.LabelsFile)

	const (
		fileW     = 10
		exactW    = 5
		distW     = 4
		cerW      = 6
		latW      = 11
		expectedW = 28
	)
	header := strings.Join([]string{
		pad(fileW, "File"),
		pad(exactW, "Exact"),
		pad(distW, "Dist"),
		pad(cerW, "CER"),
		pad(latW, "Latency(ms)"),
		pad(expectedW, "Expected"),
		"Got",
	}, " | ")
	fmt.Println(header)
	fmt.Println(strings.Repeat("-", utf8.RuneCountInString(header)+8))

	for _, res := range r.Results {
		exact := "no"
		if res.Exact {
			exact = "yes"
		}
		got := displayText(res.Normalized)
		if res.Error != "" {
			got = "[LỖI] " + res.Error
		}
		line := strings.Join([]string{
			pad(fileW, truncate(res.File, fileW)),
			pad(exactW, exact),
			pad(distW, fmt.Sprintf("%d", res.Distance)),
			pad(cerW, fmt.Sprintf("%.4f", res.CER)),
			pad(latW, fmt.Sprintf("%.2f", res.LatencyMs)),
			pad(expectedW, res.Expected),
			got,
		}, " | ")
		fmt.Println(line)
	}

	s := r.Summary
	fmt.Printf(
		"\nTổng kết: Exact %d/%d (%.2f%%) | Avg Dist %.2f | Avg CER %.4f | Avg Latency %.2f ms | Max Latency %.2f ms\n",
		s.Exact, s.Total, s.ExactRate, s.AvgDistance, s.AvgCER, s.AvgLatencyMs, s.MaxLatencyMs,
	)
}

func displayText(s string) string {
	if s == "" {
		return "(rỗng)"
	}
	replacer := strings.NewReplacer("\r\n", "\\n", "\n", "\\n", "\r", "\\n", "\t", "\\t")
	return replacer.Replace(s)
}

func pad(width int, s string) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}

func truncate(s string, width int) string {
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	return string(runes[:width])
}
