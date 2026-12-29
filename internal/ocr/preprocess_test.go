package ocr

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// ---------- helpers ----------

func fillRectNRGBA(img *image.NRGBA, x0, y0, x1, y1 int, c color.NRGBA) {
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
}

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func decodeTestGrayPNG(t *testing.T, raw []byte, wantW, wantH int) *image.Gray {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("output không phải PNG hợp lệ: %v", err)
	}
	if format != "png" {
		t.Fatalf("output format = %q, muốn png", format)
	}
	gray, ok := img.(*image.Gray)
	if !ok {
		t.Fatalf("output phải là ảnh Grayscale 8-bit (*image.Gray), nhận %T", img)
	}
	if wantW > 0 && gray.Bounds().Dx() != wantW {
		t.Fatalf("chiều rộng output = %d, muốn %d", gray.Bounds().Dx(), wantW)
	}
	if wantH > 0 && gray.Bounds().Dy() != wantH {
		t.Fatalf("chiều cao output = %d, muốn %d", gray.Bounds().Dy(), wantH)
	}
	return gray
}

// countGrayValues đếm số pixel đen (0), trắng (255) và các giá trị xám khác.
func countGrayValues(gray *image.Gray) (black, white, other int) {
	for _, v := range gray.Pix {
		switch v {
		case 0:
			black++
		case 255:
			white++
		default:
			other++
		}
	}
	return black, white, other
}

// inkMaskFromImage đếm số pixel mực (luminance sau khi phủ nền trắng < threshold),
// độc lập với code tiền xử lý để đối chiếu bất biến "không làm mất nét chữ".
func inkMaskFromImage(src image.Image, threshold uint8) (count int, w, h int, mask []bool) {
	b := src.Bounds()
	w, h = b.Dx(), b.Dy()
	mask = make([]bool, w*h)
	thr := uint32(threshold)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			a8 := a >> 8
			lum := (299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000
			lum += 255 - a8
			if lum < thr {
				mask[y*w+x] = true
				count++
			}
		}
	}
	return count, w, h, mask
}

// makeSyntheticNoisyGlyphImage tạo ảnh 100×15 nền trong suốt gồm:
//   - 2 nét chữ chính (mỗi nét 5×8 = 40 px) tại x=20..24 và x=28..32, y=4..11
//   - 1 dấu tiếng Việt nhỏ (2×1 px) tại (22..23, 2), cách nét chính 2 px theo chiều dọc
//   - 3 cụm nhiễu xa chữ: 2×2 px tại (37..38, 5..6), 1 px tại (5, 12), 3×1 px tại (70..72, 1)
func makeSyntheticNoisyGlyphImage() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 15))
	black := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	// Nét chữ chính
	fillRectNRGBA(img, 20, 4, 24, 11, black)
	fillRectNRGBA(img, 28, 4, 32, 11, black)
	// Dấu sát nét chính (phải được giữ)
	fillRectNRGBA(img, 22, 2, 23, 2, black)
	// Nhiễu xa chữ (phải bị loại)
	fillRectNRGBA(img, 37, 5, 38, 6, black)
	img.SetNRGBA(5, 12, black)
	fillRectNRGBA(img, 70, 1, 72, 1, black)
	return img
}

// ---------- tests ----------

func TestNormalizeToGrayPNG_SyntheticDenoisePreservesDiacritic(t *testing.T) {
	raw := encodeTestPNG(t, makeSyntheticNoisyGlyphImage())
	out, stats, err := NormalizeToGrayPNG(raw, 1<<20)
	if err != nil {
		t.Fatalf("NormalizeToGrayPNG: %v", err)
	}

	if stats.OriginalWidth != 100 || stats.OriginalHeight != 15 || stats.Format != "png" {
		t.Errorf("thông tin gốc sai: %+v", stats)
	}
	if stats.Components != 6 || stats.MainComponents != 2 {
		t.Errorf("Components=%d MainComponents=%d, muốn 6 và 2", stats.Components, stats.MainComponents)
	}
	if stats.KeptComponents != 3 {
		t.Errorf("KeptComponents=%d, muốn 3 (2 nét chính + 1 dấu)", stats.KeptComponents)
	}
	if stats.RemovedNoiseComponents != 3 || stats.RemovedNoisePixels != 8 {
		t.Errorf("khử nhiễu sai: RemovedNoiseComponents=%d RemovedNoisePixels=%d, muốn 3 và 8",
			stats.RemovedNoiseComponents, stats.RemovedNoisePixels)
	}
	// Nội dung còn lại: x=20..32 (13 px), y=2..11 (10 px) -> scale = ceil(64/10) = 7.
	if stats.ContentWidth != 13 || stats.ContentHeight != 10 {
		t.Errorf("ContentWidth=%d ContentHeight=%d, muốn 13x10 (nhiễu xa chữ phải bị cắt khỏi bbox)",
			stats.ContentWidth, stats.ContentHeight)
	}
	if stats.Scale != 7 {
		t.Errorf("Scale=%d, muốn 7", stats.Scale)
	}
	wantW, wantH := 13*7+2*20, 10*7+2*20
	if stats.ProcessedWidth != wantW || stats.ProcessedHeight != wantH {
		t.Errorf("Processed=%dx%d, muốn %dx%d", stats.ProcessedWidth, stats.ProcessedHeight, wantW, wantH)
	}
	if stats.ProcessedHeight < MinRecommendedPx {
		t.Errorf("chiều cao output = %d, phải >= %d", stats.ProcessedHeight, MinRecommendedPx)
	}

	gray := decodeTestGrayPNG(t, out, wantW, wantH)
	black, white, other := countGrayValues(gray)
	if other != 0 {
		t.Errorf("output phải nhị phân (chỉ 0/255), có %d pixel xám khác", other)
	}
	// Chỉ còn 2 nét chính (80 px) + dấu (2 px) = 82 px mực, mỗi px phóng thành 7×7.
	if wantBlack := (80 + 2) * 7 * 7; black != wantBlack {
		t.Errorf("số pixel đen = %d, muốn %d (đã loại đúng 8 px nhiễu, không mất nét/dấu)", black, wantBlack)
	}
	if black+white != wantW*wantH {
		t.Errorf("tổng pixel = %d, muốn %d", black+white, wantW*wantH)
	}

	// Dấu tại gốc (22,2) -> nằm trong khối output bắt đầu tại (pad+(22-20)*7, pad+0) = (34,20), rộng 14, cao 7.
	for y := 20; y < 27; y++ {
		for x := 34; x < 48; x++ {
			if gray.GrayAt(x, y).Y != 0 {
				t.Fatalf("dấu tiếng Việt tại (%d,%d) đã bị mất (giá trị %d)", x, y, gray.GrayAt(x, y).Y)
			}
		}
	}

	// Lề trắng 20 px mỗi phía phải là nền trắng.
	for y := 0; y < wantH; y++ {
		for x := 0; x < wantW; x++ {
			if x < 20 || x >= wantW-20 || y < 20 || y >= wantH-20 {
				if v := gray.GrayAt(x, y).Y; v != 255 {
					t.Fatalf("lề tại (%d,%d) = %d, muốn 255", x, y, v)
				}
			}
		}
	}
}

func TestNormalizeToGrayPNG_OpaqueWhiteBackgroundAndNoise(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 15))
	fillRectNRGBA(img, 0, 0, 99, 14, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	black := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	grayish := color.NRGBA{R: 190, G: 190, B: 190, A: 255} // sáng hơn ngưỡng 128 -> không phải mực
	fillRectNRGBA(img, 20, 4, 29, 11, black)               // nét chính 10×8 = 80 px
	fillRectNRGBA(img, 60, 5, 62, 5, black)                // nhiễu 3 px xa chữ
	img.SetNRGBA(80, 10, grayish)                          // không phải mực

	out, stats, err := NormalizeToGrayPNG(encodeTestPNG(t, img), 1<<20)
	if err != nil {
		t.Fatalf("NormalizeToGrayPNG: %v", err)
	}
	if stats.Components != 2 || stats.MainComponents != 1 || stats.KeptComponents != 1 {
		t.Errorf("Components=%d Main=%d Kept=%d, muốn 2/1/1", stats.Components, stats.MainComponents, stats.KeptComponents)
	}
	if stats.RemovedNoiseComponents != 1 || stats.RemovedNoisePixels != 3 {
		t.Errorf("khử nhiễu sai: comps=%d pixels=%d, muốn 1 và 3", stats.RemovedNoiseComponents, stats.RemovedNoisePixels)
	}
	if stats.ContentWidth != 10 || stats.ContentHeight != 8 || stats.Scale != 8 {
		t.Errorf("content=%dx%d scale=%d, muốn 10x8 scale 8", stats.ContentWidth, stats.ContentHeight, stats.Scale)
	}
	if stats.ProcessedHeight != 8*8+40 {
		t.Errorf("ProcessedHeight=%d, muốn %d", stats.ProcessedHeight, 8*8+40)
	}

	gray := decodeTestGrayPNG(t, out, stats.ProcessedWidth, stats.ProcessedHeight)
	blackPx, _, other := countGrayValues(gray)
	if other != 0 {
		t.Errorf("output phải nhị phân, có %d pixel xám khác", other)
	}
	if wantBlack := 80 * 8 * 8; blackPx != wantBlack {
		t.Errorf("số pixel đen = %d, muốn %d", blackPx, wantBlack)
	}
}

func TestNormalizeToGrayPNG_AlphaThresholdComposite(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 15))
	// alpha=200, đen -> luminance phủ nền trắng = 55 < 128 => mực.
	fillRectNRGBA(img, 20, 4, 24, 11, color.NRGBA{R: 0, G: 0, B: 0, A: 200})
	// alpha=100, đen -> luminance = 155 >= 128 => không phải mực (bị bỏ qua từ đầu, không tính là nhiễu).
	img.SetNRGBA(60, 10, color.NRGBA{R: 0, G: 0, B: 0, A: 100})
	// Xám đậm đục (luminance 100 < 128) nhưng 1 px đơn lẻ, xa chữ -> nhiễu bị loại.
	img.SetNRGBA(70, 3, color.NRGBA{R: 100, G: 100, B: 100, A: 255})

	out, stats, err := NormalizeToGrayPNG(encodeTestPNG(t, img), 1<<20)
	if err != nil {
		t.Fatalf("NormalizeToGrayPNG: %v", err)
	}
	if stats.Components != 2 {
		t.Errorf("Components=%d, muốn 2 (nét chính + 1 nhiễu; pixel alpha thấp không tính)", stats.Components)
	}
	if stats.MainComponents != 1 || stats.KeptComponents != 1 {
		t.Errorf("Main=%d Kept=%d, muốn 1/1", stats.MainComponents, stats.KeptComponents)
	}
	if stats.RemovedNoisePixels != 1 {
		t.Errorf("RemovedNoisePixels=%d, muốn 1", stats.RemovedNoisePixels)
	}

	gray := decodeTestGrayPNG(t, out, stats.ProcessedWidth, stats.ProcessedHeight)
	blackPx, _, other := countGrayValues(gray)
	if other != 0 {
		t.Errorf("output phải nhị phân, có %d pixel xám khác", other)
	}
	if wantBlack := 5 * 8 * stats.Scale * stats.Scale; blackPx != wantBlack {
		t.Errorf("số pixel đen = %d, muốn %d", blackPx, wantBlack)
	}
}

func TestNormalizeToGrayPNG_BlankImage(t *testing.T) {
	raw := encodeTestPNG(t, image.NewNRGBA(image.Rect(0, 0, 100, 15)))
	out, stats, err := NormalizeToGrayPNG(raw, 1<<20)
	if err != nil {
		t.Fatalf("NormalizeToGrayPNG ảnh trống: %v", err)
	}
	if stats.Components != 0 || stats.Scale != 5 {
		t.Errorf("Components=%d Scale=%d, muốn 0 và 5", stats.Components, stats.Scale)
	}
	if stats.ProcessedWidth != 500 || stats.ProcessedHeight != 75 {
		t.Errorf("Processed=%dx%d, muốn 500x75", stats.ProcessedWidth, stats.ProcessedHeight)
	}
	gray := decodeTestGrayPNG(t, out, 500, 75)
	black, white, _ := countGrayValues(gray)
	if black != 0 || white != 500*75 {
		t.Errorf("ảnh trống phải toàn trắng: black=%d white=%d", black, white)
	}
}

func TestNormalizeToGrayPNG_ThinHorizontalLineStillReachesMinHeight(t *testing.T) {
	// Mô phỏng ảnh mẫu nhỏ trong handler_test.go: nền trong suốt + 1 vệt ngang 1 px.
	for _, size := range [][2]int{{120, 40}, {100, 36}} {
		w, h := size[0], size[1]
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for x := 5; x < w-5; x++ {
			img.SetNRGBA(x, h/2, color.NRGBA{R: 10, G: 10, B: 10, A: 255})
		}
		out, stats, err := NormalizeToGrayPNG(encodeTestPNG(t, img), 1<<20)
		if err != nil {
			t.Fatalf("%dx%d: %v", w, h, err)
		}
		if stats.ProcessedHeight < MinRecommendedPx {
			t.Errorf("%dx%d: chiều cao output = %d, phải >= %d", w, h, stats.ProcessedHeight, MinRecommendedPx)
		}
		if stats.Components != 1 || stats.MainComponents != 1 || stats.RemovedNoisePixels != 0 {
			t.Errorf("%dx%d: stats khử nhiễu sai: %+v", w, h, stats)
		}
		gray := decodeTestGrayPNG(t, out, stats.ProcessedWidth, stats.ProcessedHeight)
		black, _, other := countGrayValues(gray)
		if other != 0 {
			t.Errorf("%dx%d: output không nhị phân", w, h)
		}
		if wantBlack := (w - 10) * stats.Scale * stats.Scale; black != wantBlack {
			t.Errorf("%dx%d: black=%d, muốn %d", w, h, black, wantBlack)
		}
	}
}

func TestNormalizeToGrayPNG_OptionsAreTunable(t *testing.T) {
	raw := encodeTestPNG(t, makeSyntheticNoisyGlyphImage())

	// DiacriticMaxDistance = 0: dấu tại y=2 không còn nằm trong dải chữ (y=4..11) và cách nét chính 2 px
	// -> bị loại như nhiễu.
	opts := DefaultPreprocessOptions()
	opts.DiacriticMaxDistance = 0
	out, stats, err := NormalizeToGrayPNGWithOptions(raw, 1<<20, opts)
	if err != nil {
		t.Fatalf("WithOptions: %v", err)
	}
	if stats.KeptComponents != 2 || stats.RemovedNoisePixels != 10 || stats.RemovedNoiseComponents != 4 {
		t.Errorf("khi DiacriticMaxDistance=0: Kept=%d RemovedPx=%d RemovedComp=%d, muốn 2/10/4",
			stats.KeptComponents, stats.RemovedNoisePixels, stats.RemovedNoiseComponents)
	}
	if stats.ContentHeight != 8 || stats.Scale != 8 {
		t.Errorf("khi DiacriticMaxDistance=0: ContentHeight=%d Scale=%d, muốn 8 và 8", stats.ContentHeight, stats.Scale)
	}
	gray := decodeTestGrayPNG(t, out, stats.ProcessedWidth, stats.ProcessedHeight)
	black, _, other := countGrayValues(gray)
	if other != 0 || black != 80*8*8 {
		t.Errorf("khi DiacriticMaxDistance=0: black=%d other=%d, muốn %d và 0", black, other, 80*8*8)
	}

	// TargetContentHeight = 80 -> scale 8 (nội dung 10 px) -> 144×120.
	opts = DefaultPreprocessOptions()
	opts.TargetContentHeight = 80
	_, stats, err = NormalizeToGrayPNGWithOptions(raw, 1<<20, opts)
	if err != nil {
		t.Fatalf("WithOptions (target 80): %v", err)
	}
	if stats.Scale != 8 || stats.ProcessedWidth != 13*8+40 || stats.ProcessedHeight != 10*8+40 {
		t.Errorf("target 80: scale=%d processed=%dx%d, muốn 8 và 144x120",
			stats.Scale, stats.ProcessedWidth, stats.ProcessedHeight)
	}

	// PadPx = 0 -> không bù lề; nội dung 13×10 scale 7 -> 91×70.
	opts = DefaultPreprocessOptions()
	opts.PadPx = 0
	_, stats, err = NormalizeToGrayPNGWithOptions(raw, 1<<20, opts)
	if err != nil {
		t.Fatalf("WithOptions (pad 0): %v", err)
	}
	if stats.ProcessedWidth != 91 || stats.ProcessedHeight != 70 {
		t.Errorf("pad 0: processed=%dx%d, muốn 91x70", stats.ProcessedWidth, stats.ProcessedHeight)
	}
}

func TestNormalizeToGrayPNG_Errors(t *testing.T) {
	if _, _, err := NormalizeToGrayPNG(nil, 1024); !errors.Is(err, ErrEmptyImage) {
		t.Errorf("raw rỗng: err=%v, muốn ErrEmptyImage", err)
	}
	if _, _, err := NormalizeToGrayPNG([]byte("not an image"), 1024); !errors.Is(err, ErrInvalidImage) {
		t.Errorf("raw rác: err=%v, muốn ErrInvalidImage", err)
	}
	raw := encodeTestPNG(t, makeSyntheticNoisyGlyphImage())
	if _, _, err := NormalizeToGrayPNG(raw, 10); !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("vượt maxBytes: err=%v, muốn ErrImageTooLarge", err)
	}
}

// TestNormalizeToGrayPNG_ExampleImages kiểm tra pipeline mới trên đúng 5 ảnh mẫu example/mau*.png.
func TestNormalizeToGrayPNG_ExampleImages(t *testing.T) {
	names := []string{"mau1.png", "mau2.png", "mau3.png", "mau4.png", "mau5.png"}
	for _, name := range names {
		name := name
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("..", "..", "example", name)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("đọc %s: %v", path, err)
			}

			src, _, err := image.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("decode ảnh mẫu: %v", err)
			}

			out, stats, err := NormalizeToGrayPNG(raw, 4*1024*1024)
			if err != nil {
				t.Fatalf("NormalizeToGrayPNG: %v", err)
			}

			t.Logf("stats: comps=%d main=%d kept=%d removedComps=%d removedPx=%d content=%dx%d scale=%d out=%dx%d",
				stats.Components, stats.MainComponents, stats.KeptComponents,
				stats.RemovedNoiseComponents, stats.RemovedNoisePixels,
				stats.ContentWidth, stats.ContentHeight, stats.Scale,
				stats.ProcessedWidth, stats.ProcessedHeight)

			if stats.OriginalWidth != 100 || stats.OriginalHeight != 15 || stats.Format != "png" {
				t.Errorf("thông tin gốc sai: %+v", stats)
			}
			// 5 ảnh đều có 1-4 thành phần chữ lớn (chữ dính nét nên có ảnh chỉ còn 1 khối);
			// phần còn lại chủ yếu là nhiễu hạt.
			if stats.Components < 30 {
				t.Errorf("Components=%d, muốn >= 30 (đúng đặc điểm ảnh mẫu)", stats.Components)
			}
			if stats.MainComponents < 1 || stats.MainComponents > 4 {
				t.Errorf("MainComponents=%d, muốn trong khoảng 1..4", stats.MainComponents)
			}
			if stats.KeptComponents < stats.MainComponents {
				t.Errorf("KeptComponents=%d < MainComponents=%d", stats.KeptComponents, stats.MainComponents)
			}
			if stats.RemovedNoiseComponents < 10 || stats.RemovedNoisePixels < 8 {
				t.Errorf("khử nhiễu quá ít: removedComps=%d removedPx=%d, muốn >= 10 và >= 8",
					stats.RemovedNoiseComponents, stats.RemovedNoisePixels)
			}
			if stats.ContentWidth < 40 || stats.ContentWidth > 80 || stats.ContentHeight < 10 || stats.ContentHeight > 15 {
				t.Errorf("content=%dx%d nằm ngoài khoảng hợp lý 40..80 × 10..15", stats.ContentWidth, stats.ContentHeight)
			}
			if stats.Scale < 4 {
				t.Errorf("Scale=%d, muốn >= 4 (nội dung ~15 px phóng lên >= 64 px)", stats.Scale)
			}

			opts := DefaultPreprocessOptions()
			wantW := stats.ContentWidth*stats.Scale + 2*opts.PadPx
			wantH := stats.ContentHeight*stats.Scale + 2*opts.PadPx
			if wantH < opts.MinOutputHeight {
				wantH = stats.ProcessedHeight // trường hợp phải bù thêm lề
			}
			if stats.ProcessedWidth != wantW || stats.ProcessedHeight != wantH {
				t.Errorf("Processed=%dx%d, muốn %dx%d", stats.ProcessedWidth, stats.ProcessedHeight, wantW, wantH)
			}
			if stats.ProcessedHeight < MinRecommendedPx {
				t.Errorf("chiều cao output = %d, phải >= %d", stats.ProcessedHeight, MinRecommendedPx)
			}

			gray := decodeTestGrayPNG(t, out, wantW, wantH)
			black, white, other := countGrayValues(gray)
			if other != 0 {
				t.Errorf("output phải nhị phân (chỉ 0/255), có %d pixel xám khác", other)
			}
			if black+white != wantW*wantH {
				t.Errorf("tổng pixel = %d, muốn %d", black+white, wantW*wantH)
			}

			// Bất biến: mọi pixel mực ban đầu (trừ đúng số pixel nhiễu bị loại) đều được giữ
			// và phóng đúng Scale×Scale; không mất nét chữ/dấu nào.
			totalInk, _, _, _ := inkMaskFromImage(src, opts.InkThreshold)
			keptInk := totalInk - stats.RemovedNoisePixels
			if wantBlack := keptInk * stats.Scale * stats.Scale; black != wantBlack {
				t.Errorf("số pixel đen = %d, muốn %d (totalInk=%d, removed=%d, scale=%d)",
					black, wantBlack, totalInk, stats.RemovedNoisePixels, stats.Scale)
			}

			// Lề trắng mỗi phía phải sạch (toàn 255).
			for y := 0; y < wantH; y++ {
				for x := 0; x < wantW; x++ {
					if x < opts.PadPx || x >= wantW-opts.PadPx || y < opts.PadPx || y >= wantH-opts.PadPx {
						if v := gray.GrayAt(x, y).Y; v != 255 {
							t.Fatalf("lề tại (%d,%d) = %d, muốn 255", x, y, v)
						}
					}
				}
			}
		})
	}
}
