package ocr

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"strings"

	_ "golang.org/x/image/bmp"
	xDraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

var (
	ErrEmptyImage    = errors.New("dữ liệu ảnh trống")
	ErrImageTooLarge = errors.New("dung lượng ảnh vượt quá giới hạn cho phép")
	ErrInvalidImage  = errors.New("dữ liệu không phải định dạng ảnh hợp lệ")
)

const (
	MaxDimensionPx   = 6000
	MinRecommendedPx = 64
)

// PreprocessStats thống kê quá trình tiền xử lý (giữ các trường cũ, bổ sung thêm
// vài bộ đếm để debug/tinh chỉnh ngưỡng khử nhiễu).
type PreprocessStats struct {
	OriginalWidth   int
	OriginalHeight  int
	ProcessedWidth  int
	ProcessedHeight int
	Format          string

	// Scale là hệ số phóng đại nguyên đã áp dụng cho vùng nội dung.
	Scale int
	// Components là tổng số thành phần liên thông (8 hướng) trong ink mask gốc.
	Components int
	// MainComponents là số thành phần được xem là nét chữ chính (diện tích/chiều cao lớn).
	MainComponents int
	// KeptComponents là số thành phần được giữ lại sau khử nhiễu (chữ chính + dấu + hạt bị loại trừ).
	KeptComponents int
	// RemovedNoiseComponents / RemovedNoisePixels là số thành phần/hạt nhiễu bị loại bỏ.
	RemovedNoiseComponents int
	RemovedNoisePixels     int
	// ContentWidth / ContentHeight là kích thước bounding box nội dung (trước khi phóng & bù lề).
	ContentWidth  int
	ContentHeight int
}

// PreprocessOptions tập trung toàn bộ ngưỡng/tham số của pipeline tiền xử lý để dễ tinh chỉnh.
// Dùng DefaultPreprocessOptions() rồi ghi đè trường cần đổi.
type PreprocessOptions struct {
	// InkThreshold: sau khi phủ nền trắng, pixel có luminance < ngưỡng này được coi là mực (mặc định 128).
	InkThreshold uint8
	// MainComponentMinArea / MainComponentMinHeight: thành phần được coi là nét chữ chính khi
	// diện tích >= MinArea VÀ chiều cao >= MinHeight (mặc định 12 px / 5 px).
	MainComponentMinArea   int
	MainComponentMinHeight int
	// NoiseMaxArea: chỉ xét loại bỏ các thành phần có diện tích <= ngưỡng này (mặc định 6 px).
	// Thành phần nhỏ nhưng lớn hơn (ví dụ dấu mũ/trăng trên chữ "ă") luôn được giữ.
	NoiseMaxArea int
	// DiacriticMaxDistance: giữ thành phần nhỏ nằm trong dải chữ chính HOẶC cách nét chính
	// không quá ngưỡng này (khoảng cách Chebyshev, mặc định 2 px) vì đó thường là dấu tiếng Việt.
	DiacriticMaxDistance int
	// PadPx: lề trắng mỗi phía của ảnh đầu ra (mặc định 20 px).
	PadPx int
	// TargetContentHeight: chiều cao tối thiểu của vùng nội dung sau khi phóng (mặc định 64 px).
	TargetContentHeight int
	// MinOutputHeight: chiều cao tối thiểu của toàn ảnh đầu ra; nếu thiếu sẽ bù thêm lề trắng (mặc định 64 px).
	MinOutputHeight int
	// MaxScale: hệ số phóng đại tối đa (mặc định 8).
	MaxScale int
	// BinarizeThreshold: sau khi phóng, pixel < ngưỡng thành đen (0), còn lại thành trắng (255) (mặc định 128).
	BinarizeThreshold uint8
}

// DefaultPreprocessOptions trả về bộ tham số tiền xử lý mặc định đã tinh chỉnh cho ảnh chữ nhỏ
// 100×15 px nền trong suốt, chữ đen nhị phân, nhiều hạt nhiễu và dấu tiếng Việt (như example/mau*.png).
func DefaultPreprocessOptions() PreprocessOptions {
	return PreprocessOptions{
		InkThreshold:           128,
		MainComponentMinArea:   12,
		MainComponentMinHeight: 5,
		NoiseMaxArea:           6,
		DiacriticMaxDistance:   2,
		PadPx:                  20,
		TargetContentHeight:    64,
		MinOutputHeight:        MinRecommendedPx,
		MaxScale:               8,
		BinarizeThreshold:      128,
	}
}

func sanitizeOptions(opts PreprocessOptions) PreprocessOptions {
	if opts.MainComponentMinArea < 1 {
		opts.MainComponentMinArea = 1
	}
	if opts.MainComponentMinHeight < 1 {
		opts.MainComponentMinHeight = 1
	}
	if opts.NoiseMaxArea < 0 {
		opts.NoiseMaxArea = 0
	}
	if opts.DiacriticMaxDistance < 0 {
		opts.DiacriticMaxDistance = 0
	}
	if opts.PadPx < 0 {
		opts.PadPx = 0
	}
	if opts.TargetContentHeight < 1 {
		opts.TargetContentHeight = 1
	}
	if opts.MinOutputHeight < 1 {
		opts.MinOutputHeight = 1
	}
	if opts.MaxScale < 1 {
		opts.MaxScale = 1
	}
	return opts
}

// DecodeBase64Image tách bỏ tiền tố data URI (nếu có) và giải mã Base64 an toàn.
func DecodeBase64Image(input string, maxBytes int) ([]byte, error) {
	cleaned := strings.TrimSpace(input)
	if cleaned == "" {
		return nil, ErrEmptyImage
	}
	if strings.HasPrefix(cleaned, "data:") {
		if idx := strings.IndexByte(cleaned, ','); idx != -1 {
			cleaned = cleaned[idx+1:]
		}
	}
	cleaned = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		default:
			return r
		}
	}, cleaned)

	estimated := (len(cleaned) * 3) / 4
	if maxBytes > 0 && estimated > maxBytes {
		return nil, fmt.Errorf("%w (tối đa %d bytes)", ErrImageTooLarge, maxBytes)
	}

	raw, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		// Thử RawStdEncoding nếu thiếu dấu '=' padding
		raw, err = base64.RawStdEncoding.DecodeString(cleaned)
		if err != nil {
			return nil, fmt.Errorf("%w: chuỗi Base64 không hợp lệ", ErrInvalidImage)
		}
	}
	if len(raw) == 0 {
		return nil, ErrEmptyImage
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		return nil, fmt.Errorf("%w (%d > %d bytes)", ErrImageTooLarge, len(raw), maxBytes)
	}
	return raw, nil
}

// NormalizeToGrayPNG giải mã ảnh, phủ nền trắng cho kênh trong suốt, tách ink mask nhị phân,
// khử nhiễu hạt theo thành phần liên thông (giữ dấu tiếng Việt), cắt sát nội dung, phóng to
// tới chiều cao mục tiêu, nhị phân hóa lại và bù lề trắng. Kết quả là PNG Grayscale 8-bit.
//
// Pipeline:
//  1. Composite lên nền trắng + ngưỡng luminance → ink mask.
//  2. Gán nhãn thành phần liên thông 8 hướng; xác định nét chữ chính (diện tích & chiều cao lớn).
//  3. Loại hạt nhiễu nhỏ nằm xa nét chính và ngoài dải chữ; giữ dấu tiếng Việt sát chữ/trong dải chữ.
//  4. Cắt sát bounding box nội dung còn lại, phóng hệ số nguyên (Nearest) tới chiều cao đích.
//  5. Nhị phân hóa lại (0/255) để giữ nét sắc, bù lề trắng và mã hóa PNG xám 8-bit.
func NormalizeToGrayPNG(raw []byte, maxBytes int) ([]byte, PreprocessStats, error) {
	return NormalizeToGrayPNGWithOptions(raw, maxBytes, DefaultPreprocessOptions())
}

// NormalizeToGrayPNGWithOptions giống NormalizeToGrayPNG nhưng cho phép tùy chỉnh ngưỡng tiền xử lý.
func NormalizeToGrayPNGWithOptions(raw []byte, maxBytes int, opts PreprocessOptions) ([]byte, PreprocessStats, error) {
	var stats PreprocessStats
	if len(raw) == 0 {
		return nil, stats, ErrEmptyImage
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		return nil, stats, fmt.Errorf("%w (%d > %d bytes)", ErrImageTooLarge, len(raw), maxBytes)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, stats, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxDimensionPx || cfg.Height > MaxDimensionPx {
		return nil, stats, fmt.Errorf("%w: kích thước %dx%d nằm ngoài ngưỡng cho phép", ErrInvalidImage, cfg.Width, cfg.Height)
	}

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, stats, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}

	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	stats.OriginalWidth = w
	stats.OriginalHeight = h
	stats.Format = format

	opts = sanitizeOptions(opts)

	// Bước 1: phủ nền trắng + tách ink mask nhị phân (labels: 0 = nền, -1 = mực chưa thăm).
	labels, inkPixels := buildInkLabels(src, opts.InkThreshold)
	if inkPixels == 0 {
		// Ảnh trống hoàn toàn: trả về nền trắng đã phóng đủ chiều cao tối thiểu.
		return encodeBlankGrayPNG(w, h, opts, &stats)
	}

	// Bước 2: gán nhãn thành phần liên thông 8 hướng + xác định nét chữ chính.
	comps := labelInkComponents(labels, w, h)
	stats.Components = len(comps)

	bandMinX, bandMinY, bandMaxX, bandMaxY, mainCount, mainFound := selectMainComponents(comps, opts)
	stats.MainComponents = mainCount

	// Bước 3: khử nhiễu hạt, giữ dấu tiếng Việt.
	var compNearMain []bool
	if mainFound {
		nearMain := markNearMain(labels, comps, w, h, opts.DiacriticMaxDistance)
		compNearMain = make([]bool, len(comps))
		for i, id := range labels {
			if id > 0 && nearMain[i] {
				compNearMain[id-1] = true
			}
		}
	}

	removedPixels := 0
	keptComponents := 0
	for i := range comps {
		c := &comps[i]
		switch {
		case !mainFound:
			// Không tìm thấy nét chữ chính (ảnh quá nhỏ/dị dạng): an toàn giữ toàn bộ mực.
			c.keep = true
		case c.main:
			c.keep = true
		case c.area > opts.NoiseMaxArea:
			// Thành phần vừa phải (ví dụ dấu mũ/trăng rời) luôn được giữ.
			c.keep = true
		default:
			inTextBand := c.minX >= bandMinX && c.maxX <= bandMaxX &&
				c.minY >= bandMinY && c.maxY <= bandMaxY
			if inTextBand || compNearMain[i] {
				// Dấu tiếng Việt: nằm trong dải chữ hoặc sát nét chính.
				c.keep = true
			} else {
				c.remove = true
				removedPixels += c.area
			}
		}
		if c.keep {
			keptComponents++
		}
	}
	stats.KeptComponents = keptComponents
	stats.RemovedNoiseComponents = len(comps) - keptComponents
	stats.RemovedNoisePixels = removedPixels

	if removedPixels > 0 {
		for i, id := range labels {
			if id > 0 && comps[id-1].remove {
				labels[i] = 0
			}
		}
	}

	// Bước 4: bounding box sát nội dung còn lại.
	minX, minY, maxX, maxY := w, h, -1, -1
	for y := 0; y < h; y++ {
		row := labels[y*w : (y+1)*w]
		for x, id := range row {
			if id == 0 {
				continue
			}
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if maxX < minX || maxY < minY {
		// Không còn pixel nào sau khử nhiễu (không xảy ra theo logic trên, phòng hờ).
		return encodeBlankGrayPNG(w, h, opts, &stats)
	}

	contentW := maxX - minX + 1
	contentH := maxY - minY + 1
	stats.ContentWidth = contentW
	stats.ContentHeight = contentH

	// Bước 5: cắt sát nội dung, phóng hệ số nguyên, nhị phân hóa lại.
	scale := chooseScale(contentW, contentH, opts)
	stats.Scale = scale
	scaledW := contentW * scale
	scaledH := contentH * scale

	pad := opts.PadPx
	if finalH := scaledH + 2*pad; finalH < opts.MinOutputHeight {
		pad += (opts.MinOutputHeight - finalH + 1) / 2
	}
	finalW := scaledW + 2*pad
	finalH := scaledH + 2*pad

	crop := image.NewGray(image.Rect(0, 0, contentW, contentH))
	for y := 0; y < contentH; y++ {
		srcRow := labels[(minY+y)*w+minX : (minY+y)*w+maxX+1]
		dstRow := crop.Pix[y*crop.Stride : y*crop.Stride+contentW]
		for x, id := range srcRow {
			if id != 0 {
				dstRow[x] = 0
			} else {
				dstRow[x] = 255
			}
		}
	}

	scaled := crop
	if scale > 1 {
		scaled = image.NewGray(image.Rect(0, 0, scaledW, scaledH))
		xDraw.NearestNeighbor.Scale(scaled, scaled.Bounds(), crop, crop.Bounds(), xDraw.Src, nil)
	}
	// Nhị phân hóa lại sau khi phóng để giữ nét sắc (chỉ còn 0 và 255).
	for i, v := range scaled.Pix {
		if v < opts.BinarizeThreshold {
			scaled.Pix[i] = 0
		} else {
			scaled.Pix[i] = 255
		}
	}

	// Bù lề trắng: nền trắng 255, dán ảnh đã phóng vào giữa.
	out := image.NewGray(image.Rect(0, 0, finalW, finalH))
	for i := range out.Pix {
		out.Pix[i] = 255
	}
	for y := 0; y < scaledH; y++ {
		dstOff := (pad+y)*out.Stride + pad
		srcOff := y * scaled.Stride
		copy(out.Pix[dstOff:dstOff+scaledW], scaled.Pix[srcOff:srcOff+scaledW])
	}

	stats.ProcessedWidth = finalW
	stats.ProcessedHeight = finalH

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, out); err != nil {
		return nil, stats, fmt.Errorf("lỗi mã hóa PNG trung gian: %w", err)
	}
	return buf.Bytes(), stats, nil
}

// componentInfo mô tả một thành phần liên thông 8 hướng trong ink mask.
type componentInfo struct {
	minX, minY, maxX, maxY int
	area                   int
	main                   bool
	keep                   bool
	remove                 bool
}

func (c componentInfo) width() int  { return c.maxX - c.minX + 1 }
func (c componentInfo) height() int { return c.maxY - c.minY + 1 }

// buildInkLabels tạo mảng nhãn cho ink mask: 0 = nền, -1 = pixel mực chưa thăm.
// Pixel được coi là mực nếu luminance sau khi phủ lên nền trắng < threshold.
func buildInkLabels(src image.Image, threshold uint8) ([]int32, int) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	labels := make([]int32, w*h)
	inkPixels := 0
	thr := uint32(threshold)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// RGBA() trả về giá trị 16-bit đã nhân alpha (premultiplied).
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			a8 := a >> 8
			lum := (299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000
			lum += 255 - a8 // phủ lên nền trắng
			if lum < thr {
				labels[y*w+x] = -1
				inkPixels++
			}
		}
	}
	return labels, inkPixels
}

// labelInkComponents gán nhãn thành phần liên thông 8 hướng bằng DFS trên mảng nhãn.
// Trước khi gọi: 0 = nền, -1 = mực chưa thăm. Sau khi gọi: >0 = chỉ số thành phần + 1.
func labelInkComponents(labels []int32, w, h int) []componentInfo {
	comps := make([]componentInfo, 0, 16)
	stack := make([]int32, 0, 256)
	for start := 0; start < len(labels); start++ {
		if labels[start] != -1 {
			continue
		}
		id := int32(len(comps) + 1)
		c := componentInfo{minX: w, minY: h, maxX: -1, maxY: -1}
		labels[start] = id
		stack = append(stack[:0], int32(start))
		for len(stack) > 0 {
			idx := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x := int(idx) % w
			y := int(idx) / w
			c.area++
			if x < c.minX {
				c.minX = x
			}
			if x > c.maxX {
				c.maxX = x
			}
			if y < c.minY {
				c.minY = y
			}
			if y > c.maxY {
				c.maxY = y
			}
			y0, y1 := y-1, y+1
			if y0 < 0 {
				y0 = 0
			}
			if y1 >= h {
				y1 = h - 1
			}
			x0, x1 := x-1, x+1
			if x0 < 0 {
				x0 = 0
			}
			if x1 >= w {
				x1 = w - 1
			}
			for ny := y0; ny <= y1; ny++ {
				row := ny * w
				for nx := x0; nx <= x1; nx++ {
					ni := row + nx
					if labels[ni] == -1 {
						labels[ni] = id
						stack = append(stack, int32(ni))
					}
				}
			}
		}
		comps = append(comps, c)
	}
	return comps
}

// selectMainComponents đánh dấu các thành phần là nét chữ chính và trả về bounding box dải chữ.
// Ưu tiên thành phần có diện tích >= MainComponentMinArea VÀ chiều cao >= MainComponentMinHeight;
// nếu không có, nới lỏng bỏ điều kiện chiều cao (ảnh có nét ngang mảnh); nếu vẫn không có thì
// trả mainFound = false để bước khử nhiễu giữ nguyên toàn bộ mực.
func selectMainComponents(comps []componentInfo, opts PreprocessOptions) (minX, minY, maxX, maxY, mainCount int, found bool) {
	for i := range comps {
		c := &comps[i]
		if c.area >= opts.MainComponentMinArea && c.height() >= opts.MainComponentMinHeight {
			c.main = true
			found = true
		}
	}
	if !found {
		for i := range comps {
			if comps[i].area >= opts.MainComponentMinArea {
				comps[i].main = true
				found = true
			}
		}
	}
	if !found {
		return 0, 0, 0, 0, 0, false
	}
	minX, minY = mathMaxInt, mathMaxInt
	maxX, maxY = -1, -1
	for i := range comps {
		c := &comps[i]
		if !c.main {
			continue
		}
		mainCount++
		if c.minX < minX {
			minX = c.minX
		}
		if c.maxX > maxX {
			maxX = c.maxX
		}
		if c.minY < minY {
			minY = c.minY
		}
		if c.maxY > maxY {
			maxY = c.maxY
		}
	}
	return minX, minY, maxX, maxY, mainCount, true
}

const mathMaxInt = int(^uint(0) >> 1)

// markNearMain mở rộng vùng các pixel nét chính theo bán kính maxDist (khoảng cách Chebyshev)
// bằng BFS nhiều nguồn trên lưới 8 hướng: near[p] = true nếu tồn tại pixel nét chính cách p
// không quá maxDist theo cả trục x lẫn trục y.
func markNearMain(labels []int32, comps []componentInfo, w, h, maxDist int) []bool {
	near := make([]bool, w*h)
	if maxDist < 0 {
		maxDist = 0
	}
	queue := make([]int32, 0, 1024)
	for i, id := range labels {
		if id > 0 && comps[id-1].main {
			near[i] = true
			queue = append(queue, int32(i))
		}
	}
	for step := 0; step < maxDist && len(queue) > 0; step++ {
		next := make([]int32, 0, len(queue)*2)
		for _, idx := range queue {
			x := int(idx) % w
			y := int(idx) / w
			y0, y1 := y-1, y+1
			if y0 < 0 {
				y0 = 0
			}
			if y1 >= h {
				y1 = h - 1
			}
			x0, x1 := x-1, x+1
			if x0 < 0 {
				x0 = 0
			}
			if x1 >= w {
				x1 = w - 1
			}
			for ny := y0; ny <= y1; ny++ {
				row := ny * w
				for nx := x0; nx <= x1; nx++ {
					ni := row + nx
					if !near[ni] {
						near[ni] = true
						next = append(next, int32(ni))
					}
				}
			}
		}
		queue = next
	}
	return near
}

// chooseScale chọn hệ số phóng đại nguyên để chiều cao nội dung đạt TargetContentHeight,
// đồng thời tôn trọng MaxScale và giới hạn kích thước tối đa MaxDimensionPx.
func chooseScale(contentW, contentH int, opts PreprocessOptions) int {
	scale := 1
	if contentH > 0 && opts.TargetContentHeight > contentH {
		scale = (opts.TargetContentHeight + contentH - 1) / contentH
	}
	if scale > opts.MaxScale {
		scale = opts.MaxScale
	}
	if contentW > 0 && contentH > 0 {
		longest := contentW
		if contentH > longest {
			longest = contentH
		}
		if maxByDim := MaxDimensionPx / longest; maxByDim < scale {
			scale = maxByDim
		}
	}
	if scale < 1 {
		scale = 1
	}
	return scale
}

// encodeBlankGrayPNG tạo PNG xám 8-bit toàn trắng (dùng cho ảnh không có mực).
func encodeBlankGrayPNG(w, h int, opts PreprocessOptions, stats *PreprocessStats) ([]byte, PreprocessStats, error) {
	scale := chooseScale(w, h, opts)
	outW, outH := w*scale, h*scale
	if outW > MaxDimensionPx {
		outW = MaxDimensionPx
	}
	if outH < opts.MinOutputHeight {
		outH = opts.MinOutputHeight
	}
	if outW < 1 {
		outW = 1
	}
	if outH < 1 {
		outH = 1
	}
	out := image.NewGray(image.Rect(0, 0, outW, outH))
	for i := range out.Pix {
		out.Pix[i] = 255
	}
	stats.Scale = scale
	stats.ProcessedWidth = outW
	stats.ProcessedHeight = outH

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, out); err != nil {
		return nil, *stats, fmt.Errorf("lỗi mã hóa PNG trung gian: %w", err)
	}
	return buf.Bytes(), *stats, nil
}
