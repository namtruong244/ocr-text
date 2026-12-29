package bench

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ocr-lambda-go/internal/ocr"
)

type stubEngine struct {
	text       string
	lastOpts   ocr.Options
	calls      int
	imageSizes []image.Point
}

func (s *stubEngine) Name() string { return "stub-engine" }

func (s *stubEngine) Recognize(_ context.Context, grayPNG []byte, opts ocr.Options) (string, error) {
	s.calls++
	s.lastOpts = opts
	cfg, _, err := image.DecodeConfig(bytes.NewReader(grayPNG))
	if err != nil {
		return "", err
	}
	s.imageSizes = append(s.imageSizes, image.Pt(cfg.Width, cfg.Height))
	return s.text, nil
}

func writeTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.White)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
}

func TestRunExamplesWithStubEngine(t *testing.T) {
	dir := t.TempDir()
	writeTestPNG(t, filepath.Join(dir, "b.png"), 60, 40)
	writeTestPNG(t, filepath.Join(dir, "a.png"), 60, 40)

	engine := &stubEngine{text: "  936   KHÔNG \n"}
	labels := Labels{
		"a.png": "936 không",
		"b.png": "161 chín",
	}

	report, err := RunExamples(dir, labels, Options{
		Engine:     engine,
		Lang:       "vie+eng",
		PSM:        7,
		OCRTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunExamples: %v", err)
	}
	if engine.calls != 2 {
		t.Fatalf("engine calls = %d, muốn 2", engine.calls)
	}
	if engine.lastOpts.Lang != "vie+eng" || engine.lastOpts.PSM != 7 {
		t.Fatalf("options không được truyền đúng: %+v", engine.lastOpts)
	}
	if len(report.Results) != 2 || report.Results[0].File != "a.png" || report.Results[1].File != "b.png" {
		t.Fatalf("kết quả không sắp xếp theo tên file: %+v", report.Results)
	}
	if !report.Results[0].Exact || report.Results[0].CER != 0 {
		t.Fatalf("a.png phải Exact Match: %+v", report.Results[0])
	}
	if report.Results[1].Exact {
		t.Fatalf("b.png không thể Exact Match: %+v", report.Results[1])
	}
	if report.Results[1].Distance == 0 || report.Results[1].CER <= 0 {
		t.Fatalf("b.png phải có Distance/CER > 0: %+v", report.Results[1])
	}
	if report.Summary.Total != 2 || report.Summary.Exact != 1 || report.Summary.ExactRate != 50 {
		t.Fatalf("summary sai: %+v", report.Summary)
	}
	if report.Summary.AvgCER <= 0 || report.Summary.AvgLatencyMs < 0 {
		t.Fatalf("summary metrics sai: %+v", report.Summary)
	}
}

func TestRunExamplesMissingFile(t *testing.T) {
	engine := &stubEngine{text: "936 không"}
	report, err := RunExamples(t.TempDir(), Labels{"missing.png": "936 không"}, Options{Engine: engine})
	if err != nil {
		t.Fatalf("RunExamples: %v", err)
	}
	if len(report.Results) != 1 {
		t.Fatalf("thiếu kết quả: %+v", report.Results)
	}
	r := report.Results[0]
	if r.Exact || r.Error == "" || r.CER != 1 {
		t.Fatalf("file thiếu phải được đánh dấu lỗi và CER=1: %+v", r)
	}
	if report.Summary.Exact != 0 || report.Summary.Total != 1 {
		t.Fatalf("summary sai: %+v", report.Summary)
	}
}

func TestLoadLabels(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}

	okPath := write("ok.json", `{"mau1.png":"  936   KHÔNG ","mau2.png":"161 chín"}`)
	labels, err := LoadLabels(okPath)
	if err != nil {
		t.Fatalf("LoadLabels(ok): %v", err)
	}
	if labels["mau1.png"] != "936 không" || labels["mau2.png"] != "161 chín" {
		t.Fatalf("nhãn chưa được chuẩn hóa đúng: %+v", labels)
	}

	bad := map[string]string{
		"placeholder.json": `{"mau1.png":"??? không"}`,
		"badword.json":     `{"mau1.png":"936 khong"}`,
		"twodigits.json":   `{"mau1.png":"93 không"}`,
		"fourdigits.json":  `{"mau1.png":"9360 không"}`,
		"notjson.json":     `mau1.png=936 không`,
		"empty.json":       `{}`,
	}
	for name, content := range bad {
		if _, err := LoadLabels(write(name, content)); err == nil {
			t.Errorf("%s: muốn lỗi nhưng LoadLabels thành công", name)
		}
	}

	if _, err := LoadLabels(filepath.Join(dir, "does-not-exist.json")); err == nil {
		t.Error("file nhãn không tồn tại: muốn lỗi")
	}
}
