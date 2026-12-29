package ocr

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"math"
	"math/bits"
	"regexp"
	"sort"
	"strings"
	"unicode"

	xDraw "golang.org/x/image/draw"
)

// NumberWords là từ vựng cố định gồm 10 từ chỉ số tiếng Việt (chỉ số mảng = giá trị số).
var NumberWords = []string{
	"không", "một", "hai", "ba", "bốn",
	"năm", "sáu", "bảy", "tám", "chín",
}

// WordToDigit ánh xạ từ chỉ số tiếng Việt chuẩn hóa về giá trị số 0..9.
var WordToDigit = map[string]int{
	"không": 0,
	"một":   1,
	"hai":   2,
	"ba":    3,
	"bốn":   4,
	"năm":   5,
	"sáu":   6,
	"bảy":   7,
	"tám":   8,
	"chín":  9,
}

// ConstrainedPattern là regex kiểm tra định dạng chuẩn: 3 chữ số + khoảng trắng + 1 từ chỉ số.
var ConstrainedPattern = regexp.MustCompile(`^[0-9]{3}\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$`)

var (
	threeDigitsPattern = regexp.MustCompile(`^[0-9]{3}$`)
	nonDigitPattern    = regexp.MustCompile(`[^0-9]+`)
)

const (
	// DefaultConstrainedMinConfidence là ngưỡng độ tin cậy tối thiểu để chấp nhận kết quả
	// ràng buộc không gắn cờ low_confidence.
	DefaultConstrainedMinConfidence = 0.70

	// Vị trí neo mặc định của template trên canvas 100×15 px:
	// 3 chữ số xếp cách nhau 6 px (x=8, 14, 20), từ bắt đầu ngay tại x=26.
	defaultWordAnchorX = 26
	digitSlotStrideX   = 6
	digitSlotsOffsetX  = 18 // 3 * digitSlotStrideX
)

// Tham số kênh nhị phân bất đối xứng cho điểm log-likelihood của template matching:
// nhiễu hạt chủ yếu THÊM pixel đen (p_fp ~ 8%), hiếm khi XÓA pixel chữ (p_fn ~ 2%).
var (
	llWeightHit  = math.Log((1.0 - 0.02) / 0.08)
	llWeightMiss = math.Log(0.02 / (1.0 - 0.08))
)

// InkMask lưu mặt nạ mực nhị phân (true = mực, false = nền trắng).
type InkMask struct {
	Width  int
	Height int
	Pixels []bool
}

// At trả về true nếu pixel (x, y) nằm trong biên và là pixel mực.
func (m InkMask) At(x, y int) bool {
	if x < 0 || x >= m.Width || y < 0 || y >= m.Height {
		return false
	}
	return m.Pixels[y*m.Width+x]
}

// SplitResult là kết quả tách vùng chữ số (trái) và vùng từ (phải).
type SplitResult struct {
	DigitsMask InkMask
	WordMask   InkMask
	SplitX     int
	DigitsBox  image.Rectangle
	WordBox    image.Rectangle
}

// Candidate lưu một ứng viên nhận dạng kèm nguồn và độ tin cậy chuẩn hóa (0..1).
type Candidate struct {
	Text       string
	Confidence float64
	Source     string
	UsedLang   string
}

// ConstrainedOptions cấu hình decoder ràng buộc từ vựng.
type ConstrainedOptions struct {
	Engine           Engine
	Lang             string
	PSM              int
	MaxImageBytes    int
	MinConfidence    float64
	DisableTemplate  bool
	DisableTesseract bool
	Preprocess       *PreprocessOptions
}

// ConstrainedResult là kết quả đầy đủ từ DecodeConstrained.
type ConstrainedResult struct {
	Digits         string
	Word           string
	FullText       string
	Confidence     float64
	LowConfidence  bool
	Valid          bool
	Source         string
	SplitX         int
	UsedLang       string
	TemplateRecall float64
	TemplateIoU    float64
}

// NormalizeConstrainedText chuẩn hóa chuỗi: lowercase, trim, gộp mọi khoảng trắng thành 1 dấu cách.
func NormalizeConstrainedText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// ValidateConstrained kiểm tra cặp (digits, word) có khớp định dạng nghiệp vụ hay không.
func ValidateConstrained(digits, word string) bool {
	d := strings.TrimSpace(digits)
	w := NormalizeConstrainedText(word)
	if !threeDigitsPattern.MatchString(d) {
		return false
	}
	_, ok := WordToDigit[w]
	return ok
}

// ParseConstrainedText tách chuỗi đã chuẩn hóa nếu khớp ConstrainedPattern.
func ParseConstrainedText(raw string) (digits, word string, ok bool) {
	norm := NormalizeConstrainedText(raw)
	if !ConstrainedPattern.MatchString(norm) {
		return "", "", false
	}
	parts := strings.SplitN(norm, " ", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// LevenshteinRunes tính khoảng cách sửa đổi theo rune (an toàn cho Unicode tiếng Việt).
func LevenshteinRunes(a, b string) int {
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
			m := prev[j] + 1
			if ins := curr[j-1] + 1; ins < m {
				m = ins
			}
			if sub := prev[j-1] + cost; sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}

// MapWordToLexicon ánh xạ chuỗi OCR thô về từ gần nhất trong 10 từ NumberWords.
// Trả về từ tốt nhất và độ tương đồng chuẩn hóa trong [0, 1].
func MapWordToLexicon(raw string) (string, float64) {
	cleaned := cleanWordLetters(raw)
	if cleaned == "" {
		return "", 0
	}
	cleanRunes := []rune(cleaned)
	bestWord := ""
	bestSim := -1.0

	for _, w := range NumberWords {
		if cleaned == w {
			return w, 1.0
		}
		wr := []rune(w)
		dist := LevenshteinRunes(cleaned, w)
		maxLen := len(cleanRunes)
		if len(wr) > maxLen {
			maxLen = len(wr)
		}
		sim := 1.0 - float64(dist)/float64(maxLen)

		// Xử lý rác bám đầu/cuối kiểu "Sikhông" -> "không" khi phần dư nhỏ.
		if strings.Contains(cleaned, w) && len(cleanRunes)-len(wr) <= 3 {
			containSim := float64(len(wr)) / float64(len(cleanRunes))
			if containSim > sim {
				sim = containSim
			}
		}
		if sim > bestSim {
			bestSim = sim
			bestWord = w
		}
	}
	if bestSim < 0 {
		bestSim = 0
	}
	return bestWord, clamp01(bestSim)
}

func cleanWordLetters(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ExtractInkMask giải mã ảnh thô, phủ nền trắng và tách mặt nạ mực nhị phân (chưa khử nhiễu).
func ExtractInkMask(raw []byte, maxBytes int, opts PreprocessOptions) (InkMask, PreprocessStats, error) {
	var stats PreprocessStats
	if len(raw) == 0 {
		return InkMask{}, stats, ErrEmptyImage
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		return InkMask{}, stats, fmt.Errorf("%w (%d > %d bytes)", ErrImageTooLarge, len(raw), maxBytes)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return InkMask{}, stats, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxDimensionPx || cfg.Height > MaxDimensionPx {
		return InkMask{}, stats, fmt.Errorf("%w: kích thước %dx%d nằm ngoài ngưỡng cho phép", ErrInvalidImage, cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return InkMask{}, stats, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	opts = sanitizeOptions(opts)
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	stats.OriginalWidth = w
	stats.OriginalHeight = h
	stats.Format = format

	labels, _ := buildInkLabels(src, opts.InkThreshold)
	pixels := make([]bool, len(labels))
	for i, v := range labels {
		pixels[i] = v != 0
	}
	return InkMask{Width: w, Height: h, Pixels: pixels}, stats, nil
}

// DenoiseInkMask khử nhiễu hạt bằng cùng thuật toán thành phần liên thông 8 hướng của GĐ1
// (giữ lại dấu tiếng Việt nằm trong dải chữ hoặc sát nét chữ chính).
func DenoiseInkMask(m InkMask, opts PreprocessOptions) InkMask {
	opts = sanitizeOptions(opts)
	if m.Width <= 0 || m.Height <= 0 || len(m.Pixels) == 0 {
		return m
	}
	labels := make([]int32, m.Width*m.Height)
	inkCount := 0
	for i, on := range m.Pixels {
		if on {
			labels[i] = -1
			inkCount++
		}
	}
	if inkCount == 0 {
		return InkMask{Width: m.Width, Height: m.Height, Pixels: make([]bool, len(m.Pixels))}
	}
	comps := labelInkComponents(labels, m.Width, m.Height)
	bandMinX, bandMinY, bandMaxX, bandMaxY, _, mainFound := selectMainComponents(comps, opts)
	var compNearMain []bool
	if mainFound {
		near := markNearMain(labels, comps, m.Width, m.Height, opts.DiacriticMaxDistance)
		compNearMain = make([]bool, len(comps))
		for i, id := range labels {
			if id > 0 && near[i] {
				compNearMain[id-1] = true
			}
		}
	}
	for i := range comps {
		c := &comps[i]
		switch {
		case !mainFound, c.main, c.area > opts.NoiseMaxArea:
			c.keep = true
		default:
			inBand := c.minX >= bandMinX && c.maxX <= bandMaxX && c.minY >= bandMinY && c.maxY <= bandMaxY
			if inBand || compNearMain[i] {
				c.keep = true
			} else {
				c.remove = true
			}
		}
	}
	out := make([]bool, len(labels))
	for i, id := range labels {
		if id > 0 && !comps[id-1].remove {
			out[i] = true
		}
	}
	return InkMask{Width: m.Width, Height: m.Height, Pixels: out}
}

// SplitDigitsWord tách vùng 3 chữ số (bên trái) và vùng từ chỉ số (bên phải)
// bằng chiếu dọc (vertical projection). Nếu chữ dính nét không có khoảng trống trắng,
// ước lượng vị trí cắt ở cột có tổng mực thấp nhất quanh tỷ lệ bề rộng chữ số.
func SplitDigitsWord(m InkMask) SplitResult {
	if m.Width <= 1 || m.Height <= 0 || len(m.Pixels) == 0 {
		return SplitResult{}
	}
	colInk := make([]int, m.Width)
	minX, maxX := m.Width, -1
	minY, maxY := m.Height, -1
	for y := 0; y < m.Height; y++ {
		row := m.Pixels[y*m.Width : (y+1)*m.Width]
		for x, on := range row {
			if !on {
				continue
			}
			colInk[x]++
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
	if maxX <= minX {
		return SplitResult{}
	}

	cw := maxX - minX + 1
	searchStart := minX + int(math.Round(float64(cw)*0.22))
	searchEnd := minX + int(math.Round(float64(cw)*0.55))
	if searchStart <= minX {
		searchStart = minX + 1
	}
	if searchEnd >= maxX {
		searchEnd = maxX - 1
	}
	if searchStart > searchEnd {
		searchStart = minX + cw/2
		searchEnd = searchStart
	}

	targetX := minX + int(math.Round(float64(cw)*0.35))

	// Ưu tiên khoảng trống trắng rõ rệt (colInk == 0) rộng nhất/gần targetX nhất.
	splitX := -1
	bestGapScore := -1e9
	for x := searchStart; x <= searchEnd; {
		if colInk[x] != 0 {
			x++
			continue
		}
		end := x
		for end+1 <= searchEnd && colInk[end+1] == 0 {
			end++
		}
		gapWidth := end - x + 1
		center := (x + end) / 2
		score := float64(gapWidth)*3.0 - math.Abs(float64(center-targetX))*0.5
		if score > bestGapScore {
			bestGapScore = score
			splitX = center
		}
		x = end + 1
	}

	// Nếu chữ dính nét (không có cột trắng), chọn cột có mật độ mực làm mượt thấp nhất.
	if splitX < 0 {
		bestCost := mathMaxInt
		bestDist := mathMaxInt
		for x := searchStart; x <= searchEnd; x++ {
			cost := 2 * colInk[x]
			if x > 0 {
				cost += colInk[x-1]
			}
			if x+1 < m.Width {
				cost += colInk[x+1]
			}
			dist := absInt(x - targetX)
			if cost < bestCost || (cost == bestCost && dist < bestDist) {
				bestCost = cost
				bestDist = dist
				splitX = x
			}
		}
	}

	if splitX <= minX {
		splitX = minX + 1
	}
	if splitX >= maxX {
		splitX = maxX
	}

	digitsBox := image.Rect(minX, minY, splitX, maxY+1)
	wordBox := image.Rect(splitX, minY, maxX+1, maxY+1)
	return SplitResult{
		DigitsMask: cropMask(m, digitsBox),
		WordMask:   cropMask(m, wordBox),
		SplitX:     splitX,
		DigitsBox:  digitsBox,
		WordBox:    wordBox,
	}
}

func cropMask(m InkMask, r image.Rectangle) InkMask {
	r = r.Intersect(image.Rect(0, 0, m.Width, m.Height))
	if r.Empty() {
		return InkMask{}
	}
	w, h := r.Dx(), r.Dy()
	pix := make([]bool, w*h)
	for y := 0; y < h; y++ {
		srcOff := (r.Min.Y+y)*m.Width + r.Min.X
		copy(pix[y*w:(y+1)*w], m.Pixels[srcOff:srcOff+w])
	}
	return InkMask{Width: w, Height: h, Pixels: pix}
}

func encodeMaskToGrayPNG(m InkMask, opts PreprocessOptions) ([]byte, error) {
	opts = sanitizeOptions(opts)
	if m.Width <= 0 || m.Height <= 0 {
		return nil, ErrEmptyImage
	}
	scale := chooseScale(m.Width, m.Height, opts)
	scaledW := m.Width * scale
	scaledH := m.Height * scale
	pad := opts.PadPx
	if finalH := scaledH + 2*pad; finalH < opts.MinOutputHeight {
		pad += (opts.MinOutputHeight - finalH + 1) / 2
	}
	finalW := scaledW + 2*pad
	finalH := scaledH + 2*pad

	crop := image.NewGray(image.Rect(0, 0, m.Width, m.Height))
	for i, on := range m.Pixels {
		if on {
			crop.Pix[i] = 0
		} else {
			crop.Pix[i] = 255
		}
	}
	scaled := crop
	if scale > 1 {
		scaled = image.NewGray(image.Rect(0, 0, scaledW, scaledH))
		xDraw.NearestNeighbor.Scale(scaled, scaled.Bounds(), crop, crop.Bounds(), xDraw.Src, nil)
	}
	out := image.NewGray(image.Rect(0, 0, finalW, finalH))
	for i := range out.Pix {
		out.Pix[i] = 255
	}
	for y := 0; y < scaledH; y++ {
		dstOff := (pad+y)*out.Stride + pad
		srcOff := y * scaled.Stride
		copy(out.Pix[dstOff:dstOff+scaledW], scaled.Pix[srcOff:srcOff+scaledW])
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, out); err != nil {
		return nil, fmt.Errorf("lỗi mã hóa PNG vùng cắt: %w", err)
	}
	return buf.Bytes(), nil
}

// row128 lưu một hàng tối đa 128 pixel dưới dạng bitmask để chấm điểm template rất nhanh.
type row128 struct {
	lo uint64
	hi uint64
}

func (r row128) or(o row128) row128 {
	return row128{lo: r.lo | o.lo, hi: r.hi | o.hi}
}

func shiftGlyphTo128(g glyphTemplate, dx, dy, h int) ([templateHeight]row128, int) {
	var rows [templateHeight]row128
	if h > templateHeight {
		h = templateHeight
	}
	for y := 0; y < h; y++ {
		sy := y - dy
		if sy < 0 || sy >= templateHeight {
			continue
		}
		v := g.Rows[sy]
		if v == 0 {
			continue
		}
		switch {
		case dx == 0:
			rows[y] = row128{lo: v}
		case dx > 0 && dx < 64:
			rows[y] = row128{lo: v << uint(dx), hi: v >> uint(64-dx)}
		case dx >= 64 && dx < 128:
			rows[y] = row128{hi: v << uint(dx-64)}
		case dx < 0 && dx > -64:
			rows[y] = row128{lo: v >> uint(-dx)}
		}
	}
	return rows, g.Area
}

func scoreBitmask(tmpl, img []row128, imgInk int, tmplArea int) (ll, recall, iou float64) {
	both := 0
	tCount := 0
	for i := range tmpl {
		tr := tmpl[i]
		ir := img[i]
		both += bits.OnesCount64(tr.lo&ir.lo) + bits.OnesCount64(tr.hi&ir.hi)
		tCount += bits.OnesCount64(tr.lo) + bits.OnesCount64(tr.hi)
	}
	// Nếu một phần template bị cắt ngoài biên 128 px, phần mất đó vẫn được tính là miss.
	if tmplArea > tCount {
		tCount = tmplArea
	}
	miss := tCount - both
	union := imgInk + miss
	if tCount > 0 {
		recall = float64(both) / float64(tCount)
	}
	if union > 0 {
		iou = float64(both) / float64(union)
	}
	ll = float64(both)*llWeightHit + float64(miss)*llWeightMiss
	return ll, recall, iou
}

func scoreBitmaskExact(tmpl [templateHeight]row128, img [templateHeight]row128, h, imgInk int) (ll, recall, iou float64) {
	both := 0
	tCount := 0
	for y := 0; y < h; y++ {
		tr := tmpl[y]
		ir := img[y]
		both += bits.OnesCount64(tr.lo&ir.lo) + bits.OnesCount64(tr.hi&ir.hi)
		tCount += bits.OnesCount64(tr.lo) + bits.OnesCount64(tr.hi)
	}
	miss := tCount - both
	union := imgInk + miss
	if tCount > 0 {
		recall = float64(both) / float64(tCount)
	}
	if union > 0 {
		iou = float64(both) / float64(union)
	}
	ll = float64(both)*llWeightHit + float64(miss)*llWeightMiss
	return ll, recall, iou
}

func maskToRow128(m InkMask, offsetX, offsetY int) ([templateHeight]row128, int, int) {
	var rows [templateHeight]row128
	h := m.Height - offsetY
	if h > templateHeight {
		h = templateHeight
	}
	if h < 0 {
		h = 0
	}
	w := m.Width - offsetX
	if w > 128 {
		w = 128
	}
	ink := 0
	for y := 0; y < h; y++ {
		sy := offsetY + y
		var r row128
		for x := 0; x < w; x++ {
			if m.At(offsetX+x, sy) {
				if x < 64 {
					r.lo |= uint64(1) << uint(x)
				} else {
					r.hi |= uint64(1) << uint(x-64)
				}
				ink++
			}
		}
		rows[y] = r
	}
	return rows, h, ink
}

type wordMatch struct {
	index  int
	word   string
	wordX  int
	dy     int
	score  float64
	recall float64
}

// decodeByTemplates thực hiện so khớp template 1-bit đồng thời (joint Bayes log-likelihood)
// trên toàn bộ không gian 1.000 bộ 3 chữ số × 10 từ chỉ số.
func decodeByTemplates(mask InkMask) ConstrainedResult {
	if mask.Width < 50 || mask.Width > 160 || mask.Height < 12 || mask.Height > 24 {
		return ConstrainedResult{}
	}

	offsetX := 0
	if mask.Width > 128 {
		// Căn cửa sổ 128 px vào vùng có mực đầu tiên (bù 8 px lề trái nếu có thể).
		firstX := -1
		for x := 0; x < mask.Width && firstX < 0; x++ {
			for y := 0; y < mask.Height; y++ {
				if mask.At(x, y) {
					firstX = x
					break
				}
			}
		}
		if firstX < 0 {
			return ConstrainedResult{}
		}
		offsetX = firstX - 8
		if offsetX < 0 {
			offsetX = 0
		}
		if offsetX > mask.Width-128 {
			offsetX = mask.Width - 128
		}
	}

	maxOffsetY := mask.Height - templateHeight
	if maxOffsetY < 0 {
		maxOffsetY = 0
	}
	if maxOffsetY > 6 {
		maxOffsetY = 6
	}

	// Thử dải wordX chuẩn trước (quanh x=26). Nếu recall chưa cao, mở rộng phạm vi tìm kiếm.
	wordMatches := matchWords(mask, offsetX, maxOffsetY, defaultWordAnchorX-4, defaultWordAnchorX+4)
	if len(wordMatches) == 0 {
		return ConstrainedResult{}
	}
	if wordMatches[0].recall < 0.85 {
		wider := matchWords(mask, offsetX, maxOffsetY, 16, 40)
		if len(wider) > 0 && wider[0].score > wordMatches[0].score {
			wordMatches = wider
		}
	}

	wMargin := 0.0
	if len(wordMatches) >= 2 {
		wMargin = wordMatches[0].score - wordMatches[1].score
	}

	// Đánh giá top-3 ứng viên từ kết hợp toàn bộ 1.000 bộ 3 chữ số (cả 2 biến thể chữ '0').
	topK := 3
	if len(wordMatches) < topK {
		topK = len(wordMatches)
	}

	type jointBest struct {
		digits  string
		word    string
		score   float64
		recall  float64
		iou     float64
		wi      int
		variant int
	}
	var overall jointBest
	overall.score = math.Inf(-1)
	bestPerDigits := make([]map[string]float64, topK)
	for i := range bestPerDigits {
		bestPerDigits[i] = make(map[string]float64, 64)
	}

	for wi := 0; wi < topK; wi++ {
		wm := wordMatches[wi]
		// Tính offsetY tốt nhất cho cửa sổ 15 hàng.
		baseOffY := wm.dy
		if baseOffY < 0 {
			baseOffY = 0
		}
		if baseOffY > maxOffsetY {
			baseOffY = maxOffsetY
		}
		imgRows, imgH, imgInk := maskToRow128(mask, offsetX, baseOffY)
		if imgInk == 0 {
			continue
		}
		relDY := wm.dy - baseOffY
		wShifted, _ := shiftGlyphTo128(wordTemplates[wm.index], wm.wordX, relDY, imgH)
		x0 := wm.wordX - digitSlotsOffsetX

		// 2 biến thể cho chữ số '0': căn đỉnh y=-4 (chuẩn mẫu) và baseline y=-5.
		for variant := 0; variant < 2; variant++ {
			var dShifted [3][10][templateHeight]row128
			for slot := 0; slot < 3; slot++ {
				sx := x0 + slot*digitSlotStrideX
				for d := 0; d < 10; d++ {
					tmpl := digitTemplates[d]
					if d == 0 && variant == 1 {
						tmpl = digit0AltTemplate
					}
					dShifted[slot][d], _ = shiftGlyphTo128(tmpl, sx, relDY, imgH)
				}
			}

			for a := 0; a < 10; a++ {
				var ta [templateHeight]row128
				for y := 0; y < imgH; y++ {
					ta[y] = wShifted[y].or(dShifted[0][a][y])
				}
				for b := 0; b < 10; b++ {
					var tab [templateHeight]row128
					for y := 0; y < imgH; y++ {
						tab[y] = ta[y].or(dShifted[1][b][y])
					}
					for c := 0; c < 10; c++ {
						var tabc [templateHeight]row128
						for y := 0; y < imgH; y++ {
							tabc[y] = tab[y].or(dShifted[2][c][y])
						}
						sc, rec, iou := scoreBitmaskExact(tabc, imgRows, imgH, imgInk)
						key := fmt.Sprintf("%d%d%d", a, b, c)
						if prev, exists := bestPerDigits[wi][key]; !exists || sc > prev {
							bestPerDigits[wi][key] = sc
						}
						if sc > overall.score {
							overall = jointBest{
								digits:  key,
								word:    wm.word,
								score:   sc,
								recall:  rec,
								iou:     iou,
								wi:      wi,
								variant: variant,
							}
						}
					}
				}
			}
		}
	}

	if overall.digits == "" {
		return ConstrainedResult{}
	}

	// Khoảng cách giữa bộ 3 chữ số tốt nhất và ứng viên thứ 2 khác nhau (trên cùng từ thắng).
	dScores := make([]float64, 0, len(bestPerDigits[overall.wi]))
	for _, sc := range bestPerDigits[overall.wi] {
		dScores = append(dScores, sc)
	}
	sort.Slice(dScores, func(i, j int) bool { return dScores[i] > dScores[j] })
	dMargin := 0.0
	if len(dScores) >= 2 {
		dMargin = dScores[0] - dScores[1]
	}

	// Hiệu chỉnh confidence về [0, 1].
	recFactor := clamp01((overall.recall - 0.80) / 0.18)
	iouFactor := clamp01((overall.iou - 0.40) / 0.30)
	dMarginFactor := clamp01(dMargin / 15.0)
	wMarginFactor := clamp01(wMargin / 50.0)
	conf := 0.45*recFactor + 0.25*iouFactor + 0.20*dMarginFactor + 0.10*wMarginFactor
	if overall.recall < 0.85 || overall.iou < 0.45 {
		conf *= 0.4
	}
	conf = round4(clamp01(conf))

	valid := ValidateConstrained(overall.digits, overall.word)
	return ConstrainedResult{
		Digits:         overall.digits,
		Word:           overall.word,
		FullText:       overall.digits + " " + overall.word,
		Confidence:     conf,
		LowConfidence:  !valid || conf < DefaultConstrainedMinConfidence,
		Valid:          valid,
		Source:         "template",
		TemplateRecall: round4(overall.recall),
		TemplateIoU:    round4(overall.iou),
	}
}

func matchWords(mask InkMask, offsetX, maxOffsetY, startX, endX int) []wordMatch {
	results := make([]wordMatch, 0, len(NumberWords))
	for wi, w := range NumberWords {
		best := wordMatch{index: wi, word: w, score: math.Inf(-1)}
		for baseY := 0; baseY <= maxOffsetY; baseY++ {
			imgRows, imgH, imgInk := maskToRow128(mask, offsetX, baseY)
			if imgInk == 0 {
				continue
			}
			for dy := -1; dy <= 1; dy++ {
				for wx := startX; wx <= endX; wx++ {
					tRows, tArea := shiftGlyphTo128(wordTemplates[wi], wx, dy, imgH)
					sc, rec, _ := scoreBitmask(tRows[:imgH], imgRows[:imgH], imgInk, tArea)
					if sc > best.score {
						best = wordMatch{
							index:  wi,
							word:   w,
							wordX:  wx,
							dy:     baseY + dy,
							score:  sc,
							recall: rec,
						}
					}
				}
			}
		}
		if best.score > math.Inf(-1) {
			results = append(results, best)
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].score > results[j].score })
	return results
}

func recognizeWithOptionalTSV(ctx context.Context, engine Engine, pngBytes []byte, opts Options) (OCRResult, bool, error) {
	if tsvEng, ok := engine.(TSVRecognizer); ok {
		res, err := tsvEng.RecognizeTSV(ctx, pngBytes, opts)
		return res, true, err
	}
	text, err := engine.Recognize(ctx, pngBytes, opts)
	if err != nil {
		return OCRResult{}, false, err
	}
	return OCRResult{Text: text, UsedLang: opts.Lang}, false, nil
}

// DecodeDigits nhận dạng vùng 3 chữ số bằng Tesseract (whitelist 0-9 + TSV confidence, multi-pass).
func DecodeDigits(ctx context.Context, engine Engine, digitsMask InkMask, opts PreprocessOptions) (Candidate, error) {
	if engine == nil || digitsMask.Width <= 0 || digitsMask.Height <= 0 {
		return Candidate{}, nil
	}

	variants := []struct {
		pad     int
		targetH int
		psms    []int
	}{
		{pad: 20, targetH: 72, psms: []int{7, 8}},
		{pad: 24, targetH: 90, psms: []int{7, 13}},
	}

	var best Candidate
	var lastErr error
	for _, v := range variants {
		vOpts := opts
		vOpts.PadPx = v.pad
		vOpts.TargetContentHeight = v.targetH
		pngBytes, err := encodeMaskToGrayPNG(digitsMask, vOpts)
		if err != nil {
			lastErr = err
			continue
		}
		for _, psm := range v.psms {
			if ctx.Err() != nil {
				return best, ctx.Err()
			}
			res, hasTSV, err := recognizeWithOptionalTSV(ctx, engine, pngBytes, Options{
				Lang:      "eng",
				PSM:       psm,
				Whitelist: "0123456789",
			})
			if err != nil {
				lastErr = err
				continue
			}
			cleaned := nonDigitPattern.ReplaceAllString(res.Text, "")
			if !threeDigitsPattern.MatchString(cleaned) {
				continue
			}
			conf := 0.65
			if hasTSV && res.Confidence > 0 {
				conf = clamp01(res.Confidence / 100.0)
			}
			if conf > best.Confidence {
				best = Candidate{
					Text:       cleaned,
					Confidence: conf,
					Source:     "tesseract",
					UsedLang:   res.UsedLang,
				}
			}
		}
		if best.Confidence >= 0.80 {
			break
		}
	}
	if best.Text == "" && lastErr != nil {
		return Candidate{}, lastErr
	}
	return best, nil
}

// wordWhitelist tạo danh sách ký tự duy nhất xuất hiện trong 10 từ NumberWords.
func wordWhitelist() string {
	seen := make(map[rune]bool)
	var b strings.Builder
	for _, w := range NumberWords {
		for _, r := range w {
			if !seen[r] {
				seen[r] = true
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// DecodeWord nhận dạng vùng từ chỉ số bằng Tesseract -l vie + whitelist ký tự tiếng Việt
// và ánh xạ về ứng viên gần nhất trong NumberWords bằng khoảng cách Levenshtein chuẩn hóa.
func DecodeWord(ctx context.Context, engine Engine, wordMask InkMask, lang string, opts PreprocessOptions) (Candidate, error) {
	if engine == nil || wordMask.Width <= 0 || wordMask.Height <= 0 {
		return Candidate{}, nil
	}
	effLang := strings.TrimSpace(lang)
	if effLang == "" {
		effLang = "vie"
	}
	wl := wordWhitelist()

	variants := []struct {
		pad     int
		targetH int
		psms    []int
	}{
		{pad: 20, targetH: 72, psms: []int{7, 8}},
		{pad: 24, targetH: 90, psms: []int{7}},
	}

	var best Candidate
	var lastErr error
	for _, v := range variants {
		vOpts := opts
		vOpts.PadPx = v.pad
		vOpts.TargetContentHeight = v.targetH
		pngBytes, err := encodeMaskToGrayPNG(wordMask, vOpts)
		if err != nil {
			lastErr = err
			continue
		}
		for _, psm := range v.psms {
			if ctx.Err() != nil {
				return best, ctx.Err()
			}
			res, hasTSV, err := recognizeWithOptionalTSV(ctx, engine, pngBytes, Options{
				Lang:      effLang,
				PSM:       psm,
				Whitelist: wl,
			})
			if err != nil {
				lastErr = err
				continue
			}
			mapped, sim := MapWordToLexicon(res.Text)
			if mapped == "" || sim < 0.45 {
				continue
			}
			conf := sim * 0.85
			if hasTSV && res.Confidence > 0 {
				conf = clamp01(0.60*sim + 0.40*(res.Confidence/100.0))
			}
			if conf > best.Confidence {
				best = Candidate{
					Text:       mapped,
					Confidence: conf,
					Source:     "tesseract",
					UsedLang:   res.UsedLang,
				}
			}
		}
		if best.Confidence >= 0.82 {
			break
		}
	}
	if best.Text == "" && lastErr != nil {
		return Candidate{}, lastErr
	}
	return best, nil
}

// DecodeConstrained kết hợp template matching thuần Go và nhánh Tesseract TSV/whitelist
// để trả kết quả khớp định dạng ^[0-9]{3}\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$.
func DecodeConstrained(ctx context.Context, rawImage []byte, opts ConstrainedOptions) (ConstrainedResult, PreprocessStats, error) {
	if opts.MinConfidence <= 0 || opts.MinConfidence > 1 {
		opts.MinConfidence = DefaultConstrainedMinConfidence
	}
	ppOpts := DefaultPreprocessOptions()
	if opts.Preprocess != nil {
		ppOpts = sanitizeOptions(*opts.Preprocess)
	}

	rawMask, stats, err := ExtractInkMask(rawImage, opts.MaxImageBytes, ppOpts)
	if err != nil {
		return ConstrainedResult{}, stats, err
	}
	denoised := DenoiseInkMask(rawMask, ppOpts)
	split := SplitDigitsWord(denoised)

	var tmplRes ConstrainedResult
	if !opts.DisableTemplate {
		// Template matching chạy trên mask gốc để không mất nét nào sát mép khi khử nhiễu;
		// nếu confidence chưa đạt ngưỡng (ví dụ nhiều nhiễu ngoài biên), thử thêm bản đã khử nhiễu.
		tmplRes = decodeByTemplates(rawMask)
		if tmplRes.TemplateRecall >= 0.85 && tmplRes.Confidence < opts.MinConfidence {
			alt := decodeByTemplates(denoised)
			if alt.Valid && alt.Confidence > tmplRes.Confidence {
				tmplRes = alt
			}
		}
		tmplRes.SplitX = split.SplitX
		tmplRes.LowConfidence = !tmplRes.Valid || tmplRes.Confidence < opts.MinConfidence
		if tmplRes.Valid && tmplRes.Confidence >= opts.MinConfidence {
			return tmplRes, stats, nil
		}
	}

	if opts.DisableTesseract || opts.Engine == nil {
		if tmplRes.Digits != "" || tmplRes.Word != "" {
			return tmplRes, stats, nil
		}
		return ConstrainedResult{SplitX: split.SplitX, LowConfidence: true}, stats, nil
	}

	// Nhánh Tesseract: chạy trên hai vùng đã tách (số + từ), multi-pass với whitelist & TSV.
	wordLang := "vie"
	if strings.TrimSpace(opts.Lang) != "" {
		wordLang = strings.TrimSpace(opts.Lang)
	}
	dCand, _ := DecodeDigits(ctx, opts.Engine, split.DigitsMask, ppOpts)
	wCand, _ := DecodeWord(ctx, opts.Engine, split.WordMask, wordLang, ppOpts)

	var tessRes ConstrainedResult
	if dCand.Text != "" && wCand.Text != "" && ValidateConstrained(dCand.Text, wCand.Text) {
		conf := round4(clamp01(0.55*dCand.Confidence + 0.45*wCand.Confidence))
		tessRes = ConstrainedResult{
			Digits:        dCand.Text,
			Word:          wCand.Text,
			FullText:      dCand.Text + " " + wCand.Text,
			Confidence:    conf,
			LowConfidence: conf < opts.MinConfidence,
			Valid:         true,
			Source:        "tesseract",
			SplitX:        split.SplitX,
			UsedLang:      wCand.UsedLang,
		}
	} else if ctx.Err() == nil {
		// Thử thêm 1 pass toàn ảnh (phòng trường hợp điểm cắt SplitX lệch khi chữ dính sát hoặc font lớn).
		fullPNG, err := encodeMaskToGrayPNG(denoised, ppOpts)
		if err == nil {
			res, hasTSV, err := recognizeWithOptionalTSV(ctx, opts.Engine, fullPNG, Options{
				Lang: opts.Lang,
				PSM:  opts.PSM,
			})
			if err == nil {
				if d, w, ok := ParseConstrainedText(res.Text); ok {
					conf := 0.70
					if hasTSV && res.Confidence > 0 {
						conf = round4(clamp01(res.Confidence / 100.0))
					}
					tessRes = ConstrainedResult{
						Digits:        d,
						Word:          w,
						FullText:      d + " " + w,
						Confidence:    conf,
						LowConfidence: conf < opts.MinConfidence,
						Valid:         true,
						Source:        "tesseract",
						SplitX:        split.SplitX,
						UsedLang:      res.UsedLang,
					}
				}
			}
		}
	}

	// Kết hợp hai nhánh (nếu đồng thuận sẽ cộng nhẹ độ tin cậy).
	if tmplRes.Valid && tessRes.Valid {
		if tmplRes.FullText == tessRes.FullText {
			combined := round4(clamp01(math.Max(tmplRes.Confidence, tessRes.Confidence) + 0.10))
			tmplRes.Confidence = combined
			tmplRes.LowConfidence = combined < opts.MinConfidence
			tmplRes.Source = "template+tesseract"
			tmplRes.UsedLang = tessRes.UsedLang
			return tmplRes, stats, nil
		}
		if tessRes.Confidence > tmplRes.Confidence {
			return tessRes, stats, nil
		}
		return tmplRes, stats, nil
	}
	if tessRes.Valid {
		return tessRes, stats, nil
	}
	if tmplRes.Digits != "" || tmplRes.Word != "" {
		return tmplRes, stats, nil
	}

	// Trả kết quả một phần (nếu có) với cờ low_confidence để dễ debug.
	if dCand.Text != "" || wCand.Text != "" {
		full := strings.TrimSpace(dCand.Text + " " + wCand.Text)
		return ConstrainedResult{
			Digits:        dCand.Text,
			Word:          wCand.Text,
			FullText:      full,
			Confidence:    round4(0.5 * (dCand.Confidence + wCand.Confidence)),
			LowConfidence: true,
			Valid:         false,
			Source:        "tesseract",
			SplitX:        split.SplitX,
			UsedLang:      wCand.UsedLang,
		}, stats, nil
	}
	return ConstrainedResult{SplitX: split.SplitX, LowConfidence: true}, stats, nil
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func round4(v float64) float64 {
	return float64(int64(v*10000+0.5)) / 10000
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
