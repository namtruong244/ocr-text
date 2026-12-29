package ocr

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConstrainedLexiconAndValidation(t *testing.T) {
	if len(NumberWords) != 10 {
		t.Fatalf("NumberWords phải có 10 từ, có %d", len(NumberWords))
	}
	for i, w := range NumberWords {
		if d, ok := WordToDigit[w]; !ok || d != i {
			t.Errorf("WordToDigit[%q] = (%d, %v), muốn (%d, true)", w, d, ok, i)
		}
		if !ValidateConstrained("123", w) {
			t.Errorf("ValidateConstrained(123, %q) = false", w)
		}
	}

	if norm := NormalizeConstrainedText("  936   KHÔNG \n"); norm != "936 không" {
		t.Errorf("NormalizeConstrainedText = %q", norm)
	}
	if d, w, ok := ParseConstrainedText(" 706   NĂM "); !ok || d != "706" || w != "năm" {
		t.Errorf("ParseConstrainedText = (%q, %q, %v)", d, w, ok)
	}
	if _, _, ok := ParseConstrainedText("936 khong"); ok {
		t.Errorf("không được chấp nhận từ không dấu")
	}
	if ValidateConstrained("12", "ba") || ValidateConstrained("1234", "ba") || ValidateConstrained("12a", "ba") {
		t.Errorf("ValidateConstrained không được chấp nhận số sai độ dài/ký tự")
	}

	mapCases := []struct {
		raw     string
		want    string
		minSim  float64
	}{
		{"không", "không", 1.0},
		{"  CHÍN! ", "chín", 1.0},
		{"Sikhông", "không", 0.70},
		{"nam", "năm", 0.65},
		{"bon", "bốn", 0.65},
	}
	for _, tc := range mapCases {
		got, sim := MapWordToLexicon(tc.raw)
		if got != tc.want || sim < tc.minSim {
			t.Errorf("MapWordToLexicon(%q) = (%q, %.3f), muốn (%q, >=%.2f)", tc.raw, got, sim, tc.want, tc.minSim)
		}
	}
	if got, sim := MapWordToLexicon("12345"); got != "" || sim != 0 {
		t.Errorf("chuỗi chỉ có số phải trả rỗng: (%q, %.2f)", got, sim)
	}
}

func TestSplitDigitsWord(t *testing.T) {
	// Trường hợp 1: Có khoảng trắng rõ ràng giữa vùng số và vùng từ.
	spaced := InkMask{Width: 60, Height: 15, Pixels: make([]bool, 60*15)}
	fillBlock := func(m *InkMask, x0, x1, y0, y1 int) {
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				m.Pixels[y*m.Width+x] = true
			}
		}
	}
	fillBlock(&spaced, 5, 22, 2, 12)  // vùng số (rộng 18 px)
	fillBlock(&spaced, 27, 54, 2, 12) // khoảng trắng tại x=23..26 -> giữa là 24/25
	sp := SplitDigitsWord(spaced)
	if sp.SplitX < 23 || sp.SplitX > 26 {
		t.Fatalf("spaced SplitX = %d, muốn trong [23..26]", sp.SplitX)
	}
	if sp.DigitsMask.Width <= 0 || sp.WordMask.Width <= 0 {
		t.Fatalf("mask sau tách bị rỗng: %+v", sp)
	}

	// Trường hợp 2: Chữ dính nét, có cổ thắt mật độ thấp ở x=24.
	touching := InkMask{Width: 60, Height: 15, Pixels: make([]bool, 60*15)}
	fillBlock(&touching, 5, 54, 2, 12)
	for y := 2; y <= 12; y++ {
		if y != 7 {
			touching.Pixels[y*60+24] = false
		}
	}
	sp2 := SplitDigitsWord(touching)
	if sp2.SplitX < 22 || sp2.SplitX > 26 {
		t.Fatalf("touching SplitX = %d, muốn gần 24", sp2.SplitX)
	}
}

func TestParseTSVAndEngineHelpers(t *testing.T) {
	tsv := strings.Join([]string{
		"level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext",
		"1\t1\t0\t0\t0\t0\t0\t0\t200\t80\t-1\t",
		"5\t1\t1\t1\t1\t1\t10\t12\t40\t30\t90.0\t936",
		"5\t1\t1\t1\t1\t2\t60\t12\t60\t30\t80.0\tkhông",
		"5\t1\t1\t1\t2\t1\t10\t50\t30\t20\t-1\t",
	}, "\n")
	res := parseTSVOutput(tsv)
	if res.Text != "936 không" {
		t.Fatalf("parseTSVOutput Text = %q, muốn %q", res.Text, "936 không")
	}
	if len(res.Tokens) != 2 {
		t.Fatalf("parseTSVOutput Tokens = %d, muốn 2", len(res.Tokens))
	}
	// Weighted avg: (90*3 + 80*5) / 8 = 670/8 = 83.75
	if res.Confidence < 83.7 || res.Confidence > 83.8 {
		t.Fatalf("parseTSVOutput Confidence = %.4f, muốn 83.75", res.Confidence)
	}

	if err := validateLang("vie+eng"); err != nil {
		t.Errorf("validateLang(vie+eng) lỗi không mong muốn: %v", err)
	}
	if err := validateLang("eng;rm"); err == nil {
		t.Errorf("validateLang phải từ chối ký tự lạ")
	}
	if !isMissingLangError("Error opening data file /opt/share/tessdata/vie.traineddata") {
		t.Errorf("isMissingLangError phải nhận diện lỗi thiếu traineddata")
	}
	if isMissingLangError("random tesseract warning") {
		t.Errorf("isMissingLangError báo nhầm")
	}
	wl := wordWhitelist()
	for _, r := range "khôngmộtbaăốáảíy" {
		if !strings.ContainsRune(wl, r) {
			t.Errorf("wordWhitelist thiếu ký tự %q (whitelist=%q)", r, wl)
		}
	}
}

type stubTSVEngine struct {
	name    string
	handler func(opts Options) OCRResult
	calls   []Options
}

func (s *stubTSVEngine) Name() string { return s.name }
func (s *stubTSVEngine) Recognize(_ context.Context, _ []byte, opts Options) (string, error) {
	s.calls = append(s.calls, opts)
	return s.handler(opts).Text, nil
}
func (s *stubTSVEngine) RecognizeTSV(_ context.Context, _ []byte, opts Options) (OCRResult, error) {
	s.calls = append(s.calls, opts)
	return s.handler(opts), nil
}

func renderSyntheticPNG(t *testing.T, digits string, wordIdx int, y0Alt bool, noiseCount int, dropoutRate float64, rng *rand.Rand) []byte {
	t.Helper()
	const w, h = 100, 15
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	drawTmpl := func(g glyphTemplate, x0 int) {
		for y := 0; y < templateHeight; y++ {
			row := g.Rows[y]
			for x := 0; x < g.Width; x++ {
				if (row>>uint(x))&1 == 1 {
					if rng != nil && rng.Float64() < dropoutRate {
						continue
					}
					if x0+x >= 0 && x0+x < w {
						img.Set(x0+x, y, color.NRGBA{A: 255})
					}
				}
			}
		}
	}
	for slot := 0; slot < 3; slot++ {
		d := int(digits[slot] - '0')
		g := digitTemplates[d]
		if d == 0 && y0Alt {
			g = digit0AltTemplate
		}
		drawTmpl(g, 8+slot*digitSlotStrideX)
	}
	drawTmpl(wordTemplates[wordIdx], defaultWordAnchorX)
	if rng != nil {
		for i := 0; i < noiseCount; i++ {
			nx := rng.Intn(85)
			ny := rng.Intn(h)
			img.Set(nx, ny, color.NRGBA{A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode synthetic png: %v", err)
	}
	return buf.Bytes()
}

func TestDecodeConstrained_RealExamples(t *testing.T) {
	examplesDir := filepath.Join("..", "..", "example")
	labelsRaw, err := os.ReadFile(filepath.Join(examplesDir, "labels.json"))
	if err != nil {
		t.Fatalf("đọc labels.json: %v", err)
	}
	var labels map[string]string
	if err := json.Unmarshal(labelsRaw, &labels); err != nil {
		t.Fatalf("parse labels.json: %v", err)
	}
	for name, expected := range labels {
		raw, err := os.ReadFile(filepath.Join(examplesDir, name))
		if err != nil {
			t.Fatalf("đọc %s: %v", name, err)
		}
		res, stats, err := DecodeConstrained(context.Background(), raw, ConstrainedOptions{
			DisableTesseract: true,
		})
		if err != nil {
			t.Fatalf("%s: lỗi không mong muốn: %v", name, err)
		}
		if stats.OriginalWidth != 100 || stats.OriginalHeight != 15 {
			t.Errorf("%s: kích thước gốc sai %dx%d", name, stats.OriginalWidth, stats.OriginalHeight)
		}
		if res.FullText != expected {
			t.Errorf("%s: FullText = %q, muốn %q (conf=%.4f rec=%.4f iou=%.4f)", name, res.FullText, expected, res.Confidence, res.TemplateRecall, res.TemplateIoU)
		}
		if !res.Valid || res.LowConfidence || res.Source != "template" {
			t.Errorf("%s: trạng thái không đạt kỳ vọng: %+v", name, res)
		}
		t.Logf("%-10s -> %q (digits=%s word=%s conf=%.4f rec=%.4f iou=%.4f splitX=%d)",
			name, res.FullText, res.Digits, res.Word, res.Confidence, res.TemplateRecall, res.TemplateIoU, res.SplitX)
	}
}

func TestDecodeConstrained_SyntheticNoisyCorpus(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	// Đảm bảo kiểm thử đủ cả 10 chữ số và 10 từ + thêm ngẫu nhiên 100 mẫu có nhiễu nặng.
	total := 100
	exact := 0
	for i := 0; i < total; i++ {
		d0 := (i + 0) % 10
		d1 := rng.Intn(10)
		d2 := rng.Intn(10)
		if i < 10 {
			d0, d1, d2 = i, i, i
		}
		digits := string([]byte{byte('0' + d0), byte('0' + d1), byte('0' + d2)})
		wordIdx := i % len(NumberWords)
		y0Alt := rng.Intn(2) == 0
		raw := renderSyntheticPNG(t, digits, wordIdx, y0Alt, 120, 0.02, rng)
		res, _, err := DecodeConstrained(context.Background(), raw, ConstrainedOptions{
			DisableTesseract: true,
		})
		if err != nil {
			t.Fatalf("synth#%d: %v", i, err)
		}
		want := digits + " " + NumberWords[wordIdx]
		if res.FullText == want && res.Valid && !res.LowConfidence {
			exact++
		} else {
			t.Errorf("synth#%d (y0Alt=%v): got=%q (conf=%.3f low=%v) want=%q",
				i, y0Alt, res.FullText, res.Confidence, res.LowConfidence, want)
		}
	}
	t.Logf("Synthetic noisy corpus: %d/%d exact", exact, total)
}

func TestDecodeConstrained_EdgeCasesRejectedByTemplate(t *testing.T) {
	encode := func(img image.Image) []byte {
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		return buf.Bytes()
	}

	// 1. Ảnh trống 100×15 -> không hợp lệ, low_confidence.
	blank := image.NewNRGBA(image.Rect(0, 0, 100, 15))
	res, _, err := DecodeConstrained(context.Background(), encode(blank), ConstrainedOptions{DisableTesseract: true})
	if err != nil || res.Valid || !res.LowConfidence {
		t.Fatalf("ảnh trống không được nhận là kết quả tin cậy: res=%+v err=%v", res, err)
	}

	// 2. Ảnh đen đặc 100×15 -> IoU rất thấp, phải gắn low_confidence.
	solid := image.NewNRGBA(image.Rect(0, 0, 100, 15))
	for y := 0; y < 15; y++ {
		for x := 0; x < 100; x++ {
			solid.Set(x, y, color.NRGBA{A: 255})
		}
	}
	res, _, err = DecodeConstrained(context.Background(), encode(solid), ConstrainedOptions{DisableTesseract: true})
	if err != nil || !res.LowConfidence {
		t.Fatalf("ảnh đen đặc phải low_confidence: res=%+v err=%v", res, err)
	}

	// 3. Ảnh kích thước khác (180×44) -> bỏ qua template, low_confidence khi tắt Tesseract.
	wide := image.NewNRGBA(image.Rect(0, 0, 180, 44))
	for x := 10; x < 170; x++ {
		wide.Set(x, 22, color.NRGBA{A: 255})
	}
	res, _, err = DecodeConstrained(context.Background(), encode(wide), ConstrainedOptions{DisableTesseract: true})
	if err != nil || res.Valid || !res.LowConfidence {
		t.Fatalf("ảnh khác kích thước phải không hợp lệ với template-only: res=%+v err=%v", res, err)
	}
}

func TestDecodeConstrained_TesseractTSVBranchAndFusion(t *testing.T) {
	// Tạo ảnh sạch 180×40 giả lập (template không áp dụng) có 2 vùng tách rõ.
	img := image.NewNRGBA(image.Rect(0, 0, 180, 40))
	for y := 10; y < 30; y++ {
		for x := 10; x < 65; x++ {
			img.Set(x, y, color.NRGBA{A: 255})
		}
		for x := 80; x < 160; x++ {
			img.Set(x, y, color.NRGBA{A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)

	stub := &stubTSVEngine{
		name: "stub-tsv",
		handler: func(opts Options) OCRResult {
			if opts.Whitelist == "0123456789" {
				if opts.PSM == 7 {
					return OCRResult{Text: "93", Confidence: 95, UsedLang: opts.Lang} // sai độ dài -> bị loại
				}
				return OCRResult{Text: "936", Confidence: 88, UsedLang: opts.Lang}
			}
			// Trả chuỗi dính rác "Sikhông" -> MapWordToLexicon sửa về "không"
			return OCRResult{Text: "Sikhông", Confidence: 85, UsedLang: opts.Lang}
		},
	}

	res, _, err := DecodeConstrained(context.Background(), buf.Bytes(), ConstrainedOptions{
		Engine:          stub,
		Lang:            "vie",
		DisableTemplate: true,
	})
	if err != nil {
		t.Fatalf("DecodeConstrained stub: %v", err)
	}
	if res.FullText != "936 không" || !res.Valid || res.Source != "tesseract" {
		t.Fatalf("kết quả nhánh Tesseract sai: %+v", res)
	}
	if res.Confidence < 0.75 {
		t.Fatalf("confidence kỳ vọng >= 0.75, có %.4f", res.Confidence)
	}
	if len(stub.calls) == 0 {
		t.Fatalf("nhánh Tesseract chưa được gọi")
	}

	// Kiểm tra cộng điểm đồng thuận template+tesseract khi ảnh bị nhiễu nặng khiến
	// confidence của template thấp hơn MinConfidence (phải gọi thêm nhánh Tesseract).
	noisyRng := rand.New(rand.NewSource(99))
	noisyPNG := renderSyntheticPNG(t, "279", 9, false, 260, 0.06, noisyRng)
	tmplOnly, _, err := DecodeConstrained(context.Background(), noisyPNG, ConstrainedOptions{
		DisableTesseract: true,
	})
	if err != nil {
		t.Fatalf("DecodeConstrained template-only noisy: %v", err)
	}
	if !tmplOnly.Valid || tmplOnly.FullText != "279 chín" {
		t.Fatalf("template-only noisy sai: %+v", tmplOnly)
	}
	if tmplOnly.Confidence >= 0.99 {
		t.Fatalf("kỳ vọng confidence nhiễu nặng < 0.99 để test fusion, nhận %.4f", tmplOnly.Confidence)
	}
	agreeStub := &stubTSVEngine{
		name: "agree-tsv",
		handler: func(opts Options) OCRResult {
			if opts.Whitelist == "0123456789" {
				return OCRResult{Text: "279", Confidence: 90, UsedLang: opts.Lang}
			}
			return OCRResult{Text: "chín", Confidence: 90, UsedLang: opts.Lang}
		},
	}
	fused, _, err := DecodeConstrained(context.Background(), noisyPNG, ConstrainedOptions{
		Engine:        agreeStub,
		MinConfidence: 0.99,
	})
	if err != nil {
		t.Fatalf("DecodeConstrained fusion: %v", err)
	}
	if fused.FullText != "279 chín" || fused.Source != "template+tesseract" || fused.Confidence <= tmplOnly.Confidence {
		t.Fatalf("hợp nhất sai: fused=%+v tmplOnly=%+v", fused, tmplOnly)
	}
}
