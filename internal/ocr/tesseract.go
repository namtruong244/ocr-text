package ocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

var ErrEngineUnavailable = errors.New("không tìm thấy bộ thực thi OCR (tesseract)")

type Options struct {
	Lang      string
	PSM       int
	Whitelist string
}

// OCRToken đại diện một từ được trả về từ đầu ra TSV của Tesseract.
type OCRToken struct {
	Text       string
	Confidence float64 // thang 0..100 từ Tesseract
	Left       int
	Top        int
	Width      int
	Height     int
	LineNum    int
}

// OCRResult chứa văn bản, độ tin cậy trung bình và metadata thực thi Tesseract.
type OCRResult struct {
	Text         string
	Confidence   float64 // trung bình có trọng số (0..100) từ các token có conf >= 0
	Tokens       []OCRToken
	UsedLang     string
	FallbackUsed bool
}

type Engine interface {
	Name() string
	Recognize(ctx context.Context, grayPNG []byte, opts Options) (string, error)
}

// TSVRecognizer là interface tùy chọn cho engine hỗ trợ trả confidence dạng TSV.
type TSVRecognizer interface {
	RecognizeTSV(ctx context.Context, grayPNG []byte, opts Options) (OCRResult, error)
}

type TesseractCLIEngine struct {
	BinaryPath     string
	TessdataPrefix string
	LibraryPath    string
	DefaultLang    string
	DefaultPSM     int
}

func NewTesseractCLIEngineFromEnv() *TesseractCLIEngine {
	lang := strings.TrimSpace(os.Getenv("TESSERACT_LANG"))
	if lang == "" {
		lang = "vie+eng"
	}
	psm := 7
	if rawPSM := strings.TrimSpace(os.Getenv("TESSERACT_PSM")); rawPSM != "" {
		if parsed, err := strconv.Atoi(rawPSM); err == nil && parsed >= 0 && parsed <= 13 {
			psm = parsed
		}
	}

	return &TesseractCLIEngine{
		BinaryPath:     resolveTesseractBinary(),
		TessdataPrefix: resolveTessdataPrefix(),
		LibraryPath:    resolveLibraryPath(),
		DefaultLang:    lang,
		DefaultPSM:     psm,
	}
}

func (e *TesseractCLIEngine) Name() string {
	return "tesseract-cli"
}

func (e *TesseractCLIEngine) Recognize(ctx context.Context, grayPNG []byte, opts Options) (string, error) {
	res, err := e.runWithFallback(ctx, grayPNG, opts, false)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// RecognizeTSV chạy Tesseract ở chế độ đầu ra TSV để lấy văn bản kèm confidence từng từ.
func (e *TesseractCLIEngine) RecognizeTSV(ctx context.Context, grayPNG []byte, opts Options) (OCRResult, error) {
	return e.runWithFallback(ctx, grayPNG, opts, true)
}

func (e *TesseractCLIEngine) runWithFallback(ctx context.Context, grayPNG []byte, opts Options, asTSV bool) (OCRResult, error) {
	lang := strings.TrimSpace(opts.Lang)
	if lang == "" {
		lang = e.DefaultLang
	}
	if lang == "" {
		lang = "vie+eng"
	}
	res, errMsg, err := e.runOnce(ctx, grayPNG, lang, opts, asTSV)
	if err == nil {
		res.UsedLang = lang
		return res, nil
	}
	// Fallback sang "eng" nếu thiếu gói ngôn ngữ trong tessdata (tránh lỗi 500 trên môi trường chỉ có eng).
	if lang != "eng" && isMissingLangError(errMsg) && ctx.Err() == nil {
		fbRes, _, fbErr := e.runOnce(ctx, grayPNG, "eng", opts, asTSV)
		if fbErr == nil {
			fbRes.UsedLang = "eng"
			fbRes.FallbackUsed = true
			return fbRes, nil
		}
	}
	return OCRResult{}, err
}

func (e *TesseractCLIEngine) runOnce(ctx context.Context, grayPNG []byte, lang string, opts Options, asTSV bool) (OCRResult, string, error) {
	bin := e.BinaryPath
	if bin == "" {
		bin = resolveTesseractBinary()
	}
	if bin == "" {
		return OCRResult{}, "", ErrEngineUnavailable
	}

	if err := validateLang(lang); err != nil {
		return OCRResult{}, "", err
	}
	if strings.ContainsAny(opts.Whitelist, "\r\n\x00") {
		return OCRResult{}, "", fmt.Errorf("whitelist chứa ký tự không hợp lệ")
	}

	psm := opts.PSM
	if psm <= 0 || psm > 13 {
		psm = e.DefaultPSM
	}
	if psm <= 0 || psm > 13 {
		psm = 7
	}

	// Truyền ảnh trực tiếp qua stdin -> stdout trên RAM, không ghi file tạm ra /tmp
	args := []string{
		"stdin",
		"stdout",
		"-l", lang,
		"--oem", "1",
		"--psm", strconv.Itoa(psm),
	}
	if opts.Whitelist != "" {
		args = append(args, "-c", "tessedit_char_whitelist="+opts.Whitelist)
	}
	if asTSV {
		args = append(args, "tsv")
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = bytes.NewReader(grayPNG)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// QUAN TRỌNG TRÊN AWS LAMBDA:
	// OMP_THREAD_LIMIT=1 tắt OpenMP multi-threading mặc định (4 luồng) của Tesseract,
	// giúp tránh tranh chấp CPU trên môi trường Lambda <= 1 vCPU và chạy nhanh hơn 3-4 lần.
	env := append([]string{}, os.Environ()...)
	env = append(env, "OMP_THREAD_LIMIT=1")
	if e.TessdataPrefix != "" {
		env = append(env, "TESSDATA_PREFIX="+e.TessdataPrefix)
	}
	if e.LibraryPath != "" && runtime.GOOS == "linux" {
		existing := os.Getenv("LD_LIBRARY_PATH")
		if existing != "" {
			env = append(env, "LD_LIBRARY_PATH="+e.LibraryPath+":"+existing)
		} else {
			env = append(env, "LD_LIBRARY_PATH="+e.LibraryPath)
		}
	}
	cmd.Env = env

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errors.Is(err, exec.ErrNotFound) {
			return OCRResult{}, errMsg, ErrEngineUnavailable
		}
		return OCRResult{}, errMsg, fmt.Errorf("lỗi chạy tesseract: %w (%s)", err, errMsg)
	}

	if asTSV {
		return parseTSVOutput(stdout.String()), strings.TrimSpace(stderr.String()), nil
	}
	return OCRResult{Text: normalizeTextOutput(stdout.String())}, strings.TrimSpace(stderr.String()), nil
}

func validateLang(lang string) error {
	if lang == "" {
		return fmt.Errorf("mã ngôn ngữ trống")
	}
	// Chỉ cho phép ký tự an toàn trong mã ngôn ngữ (ví dụ "eng", "vie+eng")
	for _, r := range lang {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '+') {
			return fmt.Errorf("mã ngôn ngữ không hợp lệ: %q", lang)
		}
	}
	return nil
}

func isMissingLangError(stderrMsg string) bool {
	lower := strings.ToLower(stderrMsg)
	return strings.Contains(lower, "error opening data file") ||
		strings.Contains(lower, "failed loading language") ||
		strings.Contains(lower, "tesseract couldn't load any languages") ||
		strings.Contains(lower, "could not initialize tesseract")
}

// parseTSVOutput phân tích đầu ra TSV của Tesseract (cấp level=5 là từng từ).
func parseTSVOutput(raw string) OCRResult {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	if len(lines) <= 1 {
		return OCRResult{}
	}

	type lineKey struct{ page, block, par, line int }
	var lineOrder []lineKey
	lineWords := make(map[lineKey][]string)

	var tokens []OCRToken
	var weightedSum float64
	var totalWeight float64

	for _, ln := range lines[1:] {
		if ln == "" {
			continue
		}
		cols := strings.SplitN(ln, "\t", 12)
		if len(cols) < 12 {
			continue
		}
		if cols[0] != "5" {
			continue
		}
		text := strings.TrimSpace(cols[11])
		if text == "" {
			continue
		}
		page, _ := strconv.Atoi(cols[1])
		block, _ := strconv.Atoi(cols[2])
		par, _ := strconv.Atoi(cols[3])
		lineNum, _ := strconv.Atoi(cols[4])
		left, _ := strconv.Atoi(cols[6])
		top, _ := strconv.Atoi(cols[7])
		width, _ := strconv.Atoi(cols[8])
		height, _ := strconv.Atoi(cols[9])
		conf, err := strconv.ParseFloat(cols[10], 64)
		if err != nil {
			conf = -1
		}

		tok := OCRToken{
			Text:       text,
			Confidence: conf,
			Left:       left,
			Top:        top,
			Width:      width,
			Height:     height,
			LineNum:    lineNum,
		}
		tokens = append(tokens, tok)

		key := lineKey{page: page, block: block, par: par, line: lineNum}
		if _, exists := lineWords[key]; !exists {
			lineOrder = append(lineOrder, key)
		}
		lineWords[key] = append(lineWords[key], text)

		if conf >= 0 {
			w := float64(len([]rune(text)))
			if w < 1 {
				w = 1
			}
			weightedSum += conf * w
			totalWeight += w
		}
	}

	outLines := make([]string, 0, len(lineOrder))
	for _, k := range lineOrder {
		if joined := strings.TrimSpace(strings.Join(lineWords[k], " ")); joined != "" {
			outLines = append(outLines, joined)
		}
	}

	res := OCRResult{
		Text:   strings.Join(outLines, "\n"),
		Tokens: tokens,
	}
	if totalWeight > 0 {
		res.Confidence = weightedSum / totalWeight
	}
	return res
}

func normalizeTextOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	rawLines := strings.Split(s, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return strings.Join(lines, "\n")
}

func resolveTesseractBinary() string {
	if custom := strings.TrimSpace(os.Getenv("TESSERACT_CMD")); custom != "" {
		return custom
	}
	candidates := []string{
		"/opt/bin/tesseract",      // AWS Lambda Layer
		"/var/task/bin/tesseract", // Đóng gói chung trong function.zip
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, `C:\Program Files\Tesseract-OCR\tesseract.exe`)
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	if path, err := exec.LookPath("tesseract"); err == nil {
		return path
	}
	return ""
}

func resolveTessdataPrefix() string {
	if custom := strings.TrimSpace(os.Getenv("TESSDATA_PREFIX")); custom != "" {
		return custom
	}
	candidates := []string{
		"/opt/share/tessdata",
		"/opt/tessdata",
		"/var/task/tessdata",
	}
	for _, dir := range candidates {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

func resolveLibraryPath() string {
	candidates := []string{"/opt/lib", "/opt/lib64", "/var/task/lib"}
	found := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			found = append(found, dir)
		}
	}
	return strings.Join(found, ":")
}
