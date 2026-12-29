package handler

import (
	"context"
	crand "crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"ocr-lambda-go/internal/ocr"
)

const (
	ModeAuto        = "auto"
	ModeConstrained = "constrained"
	ModeRaw         = "raw"

	DefaultCaptchaTTL          = 10 * time.Minute
	DefaultCaptchaMaxBodyBytes = 2 * 1024 * 1024 // 2 MB theo đặc tả API.md
)

type Config struct {
	APIKey              string
	MaxImageBytes       int
	OCRTimeout          time.Duration
	DefaultMode         string
	CaptchaTTL          time.Duration
	CaptchaMaxBodyBytes int
	CaptchaStorePath    string
}

func LoadConfigFromEnv() Config {
	maxBytes := 4 * 1024 * 1024 // 4 MB ảnh gốc (vừa giới hạn 6 MB Base64 của Lambda đồng bộ)
	if raw := strings.TrimSpace(os.Getenv("OCR_MAX_IMAGE_BYTES")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			maxBytes = parsed
		}
	}
	timeoutSec := 15
	if raw := strings.TrimSpace(os.Getenv("OCR_TIMEOUT_SECONDS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			timeoutSec = parsed
		}
	}
	captchaTTL := DefaultCaptchaTTL
	if raw := strings.TrimSpace(os.Getenv("CAPTCHA_TTL_SECONDS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			captchaTTL = time.Duration(parsed) * time.Second
		}
	}
	captchaMaxBody := DefaultCaptchaMaxBodyBytes
	if raw := strings.TrimSpace(os.Getenv("CAPTCHA_MAX_BODY_BYTES")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			captchaMaxBody = parsed
		}
	}
	mode := normalizeMode(os.Getenv("OCR_MODE"))
	if mode == "" {
		mode = ModeAuto
	}
	return Config{
		APIKey:              strings.TrimSpace(os.Getenv("OCR_API_KEY")),
		MaxImageBytes:       maxBytes,
		OCRTimeout:          time.Duration(timeoutSec) * time.Second,
		DefaultMode:         mode,
		CaptchaTTL:          captchaTTL,
		CaptchaMaxBodyBytes: captchaMaxBody,
		CaptchaStorePath:    strings.TrimSpace(os.Getenv("CAPTCHA_STORE_PATH")),
	}
}

type OCRRequest struct {
	ImageBase64 string `json:"image_base64"`
	Lang        string `json:"lang,omitempty"`
	PSM         int    `json:"psm,omitempty"`
	Mode        string `json:"mode,omitempty"`
}

type OCRResponse struct {
	Engine        string   `json:"engine"`
	ImageFormat   string   `json:"image_format"`
	ImageWidth    int      `json:"image_width"`
	ImageHeight   int      `json:"image_height"`
	ProcessingMs  float64  `json:"processing_ms"`
	LineCount     int      `json:"line_count"`
	FullText      string   `json:"full_text"`
	Lines         []string `json:"lines"`
	Digits        string   `json:"digits,omitempty"`
	Word          string   `json:"word,omitempty"`
	Confidence    float64  `json:"confidence,omitempty"`
	LowConfidence bool     `json:"low_confidence,omitempty"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

type CaptchaPostRequest struct {
	ID     string `json:"id"`
	Nick   string `json:"nick"`
	Prompt string `json:"prompt"`
	Image  string `json:"image"`
}

type CaptchaAnswerResponse struct {
	Answer string `json:"answer"`
}

type Service struct {
	cfg    Config
	engine ocr.Engine
	store  *CaptchaStore
}

func NewService(cfg Config, engine ocr.Engine) *Service {
	ttl := cfg.CaptchaTTL
	if ttl <= 0 {
		ttl = DefaultCaptchaTTL
	}
	store, err := NewCaptchaStore(ttl, cfg.CaptchaStorePath)
	if err != nil {
		// Giữ tương thích chữ ký NewService; caller cần xử lý lỗi nạp file nên dùng NewServiceWithStore.
		store, _ = NewCaptchaStore(ttl, "")
	}
	return &Service{cfg: cfg, engine: engine, store: store}
}

func NewServiceWithStore(cfg Config, engine ocr.Engine, store *CaptchaStore) *Service {
	if store == nil {
		ttl := cfg.CaptchaTTL
		if ttl <= 0 {
			ttl = DefaultCaptchaTTL
		}
		store, _ = NewCaptchaStore(ttl, "")
	}
	return &Service{cfg: cfg, engine: engine, store: store}
}

func (s *Service) captchaMaxBodyBytes() int {
	if s.cfg.CaptchaMaxBodyBytes > 0 {
		return s.cfg.CaptchaMaxBodyBytes
	}
	return DefaultCaptchaMaxBodyBytes
}

// HandleLambdaV2 xử lý cả AWS Lambda Function URL (miễn phí 100%) và API Gateway HTTP API v2.
func (s *Service) HandleLambdaV2(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	method := strings.ToUpper(req.RequestContext.HTTP.Method)
	path := req.RawPath
	if path == "" {
		path = "/"
	}

	if method == http.MethodOptions {
		return jsonV2Response(http.StatusNoContent, nil), nil
	}

	if method == http.MethodGet && path == "/health" {
		return jsonV2Response(http.StatusOK, map[string]any{
			"status":          "ok",
			"engine":          s.engine.Name(),
			"runtime":         "aws-lambda",
			"auth_required":   s.cfg.APIKey != "",
			"max_image_bytes": s.cfg.MaxImageBytes,
		}), nil
	}

	if !s.isAuthorized(
		headerCaseInsensitive(req.Headers, "x-api-key"),
		req.QueryStringParameters["key"],
		req.QueryStringParameters["api_key"],
	) {
		return jsonV2Response(http.StatusUnauthorized, ErrorResponse{Error: "API key không hợp lệ hoặc bị thiếu."}), nil
	}

	if path == "/captcha" {
		switch method {
		case http.MethodPost:
			rawJSON, err := decodeLambdaBody(req.Body, req.IsBase64Encoded)
			if err != nil {
				return jsonV2Response(http.StatusBadRequest, ErrorResponse{Error: err.Error()}), nil
			}
			status, body := s.handleCaptchaPost(ctx, rawJSON)
			return statusV2Response(status, body), nil
		case http.MethodGet:
			status, body := s.handleCaptchaGet(req.QueryStringParameters["id"])
			return statusV2Response(status, body), nil
		default:
			return jsonV2Response(http.StatusMethodNotAllowed, ErrorResponse{Error: "Phương thức không được hỗ trợ cho /captcha."}), nil
		}
	}

	if method != http.MethodPost || (path != "/api/v1/ocr" && path != "/ocr") {
		return jsonV2Response(http.StatusNotFound, ErrorResponse{Error: "Không tìm thấy endpoint. Hãy gọi POST/GET /captcha, POST /api/v1/ocr hoặc GET /health."}), nil
	}

	contentType := strings.ToLower(headerCaseInsensitive(req.Headers, "content-type"))
	rawBytes, opts, mode, statusCode, err := s.extractPayload(contentType, req.Body, req.IsBase64Encoded, req.QueryStringParameters)
	if err != nil {
		return jsonV2Response(statusCode, ErrorResponse{Error: err.Error()}), nil
	}

	resp, statusCode, err := s.runOCR(ctx, rawBytes, opts, mode)
	if err != nil {
		return jsonV2Response(statusCode, ErrorResponse{Error: err.Error()}), nil
	}
	return jsonV2Response(http.StatusOK, resp), nil
}

// ServeHTTP cho phép chạy thử nghiệm cùng logic đó bằng net/http ngay trên máy local.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/health" {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":          "ok",
			"engine":          s.engine.Name(),
			"runtime":         "local-http",
			"auth_required":   s.cfg.APIKey != "",
			"max_image_bytes": s.cfg.MaxImageBytes,
		})
		return
	}

	q := r.URL.Query()
	if !s.isAuthorized(r.Header.Get("X-API-Key"), q.Get("key"), q.Get("api_key")) {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "API key không hợp lệ hoặc bị thiếu."})
		return
	}

	if r.URL.Path == "/captcha" {
		switch r.Method {
		case http.MethodPost:
			rawJSON, ok := s.readLimitedBody(w, r, s.captchaMaxBodyBytes())
			if !ok {
				return
			}
			status, body := s.handleCaptchaPost(r.Context(), rawJSON)
			writeStatusJSON(w, status, body)
		case http.MethodGet:
			status, body := s.handleCaptchaGet(q.Get("id"))
			writeStatusJSON(w, status, body)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, ErrorResponse{Error: "Phương thức không được hỗ trợ cho /captcha."})
		}
		return
	}

	if r.Method != http.MethodPost || (r.URL.Path != "/api/v1/ocr" && r.URL.Path != "/ocr") {
		writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "Không tìm thấy endpoint. Hãy gọi POST/GET /captcha, POST /api/v1/ocr hoặc GET /health."})
		return
	}

	limit := int64(s.cfg.MaxImageBytes*2 + 4096)
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, limit))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "Không thể đọc request body."})
		return
	}

	queryMap := map[string]string{
		"lang": r.URL.Query().Get("lang"),
		"psm":  r.URL.Query().Get("psm"),
		"mode": r.URL.Query().Get("mode"),
	}
	contentType := strings.ToLower(r.Header.Get("Content-Type"))

	var rawImage []byte
	var opts ocr.Options
	var mode string
	var statusCode int

	if strings.HasPrefix(contentType, "image/") || strings.HasPrefix(contentType, "application/octet-stream") {
		if len(bodyBytes) > s.cfg.MaxImageBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, ErrorResponse{Error: ocr.ErrImageTooLarge.Error()})
			return
		}
		rawImage = bodyBytes
		opts = parseQueryOptions(queryMap)
		mode = strings.TrimSpace(queryMap["mode"])
	} else {
		rawImage, opts, mode, statusCode, err = s.extractPayload(contentType, string(bodyBytes), false, queryMap)
		if err != nil {
			writeJSON(w, statusCode, ErrorResponse{Error: err.Error()})
			return
		}
	}

	resp, statusCode, err := s.runOCR(r.Context(), rawImage, opts, mode)
	if err != nil {
		writeJSON(w, statusCode, ErrorResponse{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Service) extractPayload(
	contentType string,
	body string,
	isBase64Encoded bool,
	query map[string]string,
) ([]byte, ocr.Options, string, int, error) {
	// Trường hợp 1: Gửi trực tiếp binary ảnh (Content-Type: image/png, image/jpeg...)
	// Trên Lambda Function URL, binary payload được Lambda tự bọc Base64 với cờ IsBase64Encoded=true.
	if strings.HasPrefix(contentType, "image/") || strings.HasPrefix(contentType, "application/octet-stream") {
		var raw []byte
		var err error
		if isBase64Encoded {
			raw, err = base64.StdEncoding.DecodeString(body)
			if err != nil {
				return nil, ocr.Options{}, "", http.StatusBadRequest, ocr.ErrInvalidImage
			}
		} else {
			raw = []byte(body)
		}
		if len(raw) == 0 {
			return nil, ocr.Options{}, "", http.StatusBadRequest, ocr.ErrEmptyImage
		}
		if len(raw) > s.cfg.MaxImageBytes {
			return nil, ocr.Options{}, "", http.StatusRequestEntityTooLarge, ocr.ErrImageTooLarge
		}
		return raw, parseQueryOptions(query), strings.TrimSpace(query["mode"]), http.StatusOK, nil
	}

	// Trường hợp 2: JSON payload {"image_base64": "...", "lang": "vie+eng", "psm": 7, "mode": "auto"}
	rawJSON := []byte(body)
	if isBase64Encoded {
		decoded, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return nil, ocr.Options{}, "", http.StatusBadRequest, errors.New("body Base64 không hợp lệ")
		}
		rawJSON = decoded
	}

	var payload OCRRequest
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return nil, ocr.Options{}, "", http.StatusBadRequest, errors.New("JSON không hợp lệ")
	}

	imgBytes, err := ocr.DecodeBase64Image(payload.ImageBase64, s.cfg.MaxImageBytes)
	if err != nil {
		return nil, ocr.Options{}, "", mapErrorStatus(err), err
	}

	mode := strings.TrimSpace(payload.Mode)
	if mode == "" {
		mode = strings.TrimSpace(query["mode"])
	}
	return imgBytes, ocr.Options{Lang: payload.Lang, PSM: payload.PSM}, mode, http.StatusOK, nil
}

func (s *Service) runOCR(ctx context.Context, rawImage []byte, opts ocr.Options, requestedMode string) (OCRResponse, int, error) {
	start := time.Now()

	mode, err := s.resolveMode(requestedMode)
	if err != nil {
		return OCRResponse{}, http.StatusBadRequest, err
	}

	ocrCtx, cancel := context.WithTimeout(ctx, s.cfg.OCRTimeout)
	defer cancel()

	// Chế độ constrained: luôn chạy decoder ràng buộc (template + fallback Tesseract TSV/whitelist).
	if mode == ModeConstrained {
		cRes, stats, err := ocr.DecodeConstrained(ocrCtx, rawImage, ocr.ConstrainedOptions{
			Engine:        s.engine,
			Lang:          opts.Lang,
			PSM:           opts.PSM,
			MaxImageBytes: s.cfg.MaxImageBytes,
		})
		if err != nil {
			return OCRResponse{}, mapErrorStatus(err), err
		}
		return buildConstrainedResponse(s.engine.Name(), stats, cRes, start), http.StatusOK, nil
	}

	// Chế độ auto: thử nhanh template thuần Go (< 1ms) trước; nếu khớp tin cậy cao thì trả ngay,
	// nếu không thì chạy Tesseract thô như cũ để không ảnh hưởng ảnh văn bản tổng quát.
	if mode == ModeAuto {
		cRes, stats, err := ocr.DecodeConstrained(ocrCtx, rawImage, ocr.ConstrainedOptions{
			MaxImageBytes:    s.cfg.MaxImageBytes,
			DisableTesseract: true,
		})
		if err != nil {
			return OCRResponse{}, mapErrorStatus(err), err
		}
		if cRes.Valid && !cRes.LowConfidence {
			return buildConstrainedResponse(s.engine.Name(), stats, cRes, start), http.StatusOK, nil
		}
	}

	grayPNG, stats, err := ocr.NormalizeToGrayPNG(rawImage, s.cfg.MaxImageBytes)
	if err != nil {
		return OCRResponse{}, mapErrorStatus(err), err
	}

	text, err := s.engine.Recognize(ocrCtx, grayPNG, opts)
	if err != nil {
		return OCRResponse{}, mapErrorStatus(err), err
	}

	lines := []string{}
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
	resp := OCRResponse{
		Engine:       s.engine.Name(),
		ImageFormat:  stats.Format,
		ImageWidth:   stats.OriginalWidth,
		ImageHeight:  stats.OriginalHeight,
		ProcessingMs: float64(int64(elapsedMs*100+0.5)) / 100.0,
		LineCount:    len(lines),
		FullText:     text,
		Lines:        lines,
	}
	if mode == ModeAuto {
		if d, w, ok := ocr.ParseConstrainedText(text); ok {
			resp.Digits = d
			resp.Word = w
		}
	}
	return resp, http.StatusOK, nil
}

func buildConstrainedResponse(engineName string, stats ocr.PreprocessStats, res ocr.ConstrainedResult, start time.Time) OCRResponse {
	lines := []string{}
	if res.FullText != "" {
		lines = strings.Split(res.FullText, "\n")
	}
	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
	return OCRResponse{
		Engine:        engineName,
		ImageFormat:   stats.Format,
		ImageWidth:    stats.OriginalWidth,
		ImageHeight:   stats.OriginalHeight,
		ProcessingMs:  float64(int64(elapsedMs*100+0.5)) / 100.0,
		LineCount:     len(lines),
		FullText:      res.FullText,
		Lines:         lines,
		Digits:        res.Digits,
		Word:          res.Word,
		Confidence:    res.Confidence,
		LowConfidence: res.LowConfidence,
	}
}

func (s *Service) resolveMode(requested string) (string, error) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" {
		if m := normalizeMode(s.cfg.DefaultMode); m != "" {
			return m, nil
		}
		return ModeAuto, nil
	}
	m := normalizeMode(trimmed)
	if m == "" {
		return "", errors.New("tham số mode không hợp lệ (chỉ hỗ trợ auto, constrained, raw)")
	}
	return m, nil
}

func normalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ModeAuto:
		return ModeAuto
	case ModeConstrained:
		return ModeConstrained
	case ModeRaw:
		return ModeRaw
	default:
		return ""
	}
}

func (s *Service) handleCaptchaPost(ctx context.Context, rawJSON []byte) (int, any) {
	if len(rawJSON) > s.captchaMaxBodyBytes() {
		return http.StatusRequestEntityTooLarge, ErrorResponse{Error: "dung lượng body vượt quá giới hạn cho phép"}
	}
	var payload CaptchaPostRequest
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return http.StatusBadRequest, ErrorResponse{Error: "JSON không hợp lệ"}
	}
	if strings.TrimSpace(payload.ID) == "" {
		return http.StatusBadRequest, ErrorResponse{Error: "thiếu trường id"}
	}

	// Giải mã Base64 để kiểm tra hợp lệ và giới hạn kích thước ảnh.
	maxImg := s.cfg.MaxImageBytes
	if maxImg <= 0 {
		maxImg = s.captchaMaxBodyBytes()
	}
	imgBytes, err := ocr.DecodeBase64Image(payload.Image, maxImg)
	if err != nil {
		return mapErrorStatus(err), ErrorResponse{Error: err.Error()}
	}

	// Idempotent: nếu id đã tồn tại và còn hạn, trả lại đúng kết quả đã sinh trước đó.
	if existing, ok := s.store.Get(payload.ID); ok && existing.Answer != "" {
		return http.StatusOK, CaptchaAnswerResponse{Answer: existing.Answer}
	}

	// Giải nhanh bằng template thuần Go (~1-3 ms). Nếu không giải được, trả ngay 4 chữ số ngẫu nhiên.
	ocrCtx, cancel := context.WithTimeout(ctx, s.cfg.OCRTimeout)
	defer cancel()

	answer := ""
	cRes, _, ocrErr := ocr.DecodeConstrained(ocrCtx, imgBytes, ocr.ConstrainedOptions{
		MaxImageBytes:    maxImg,
		DisableTesseract: true,
	})
	if ocrErr != nil && errors.Is(ocrErr, ocr.ErrImageTooLarge) {
		return http.StatusRequestEntityTooLarge, ErrorResponse{Error: ocrErr.Error()}
	}
	if ocrErr == nil && cRes.Valid && !cRes.LowConfidence {
		if digitVal, ok := ocr.WordToDigit[cRes.Word]; ok {
			answer = cRes.Digits + strconv.Itoa(digitVal)
		}
	}
	if answer == "" {
		answer = randomFourDigits()
	}

	rec := CaptchaRecord{
		ID:     payload.ID,
		Answer: answer,
	}
	stored, _, err := s.store.CreateIfAbsent(rec)
	if err != nil {
		return http.StatusInternalServerError, ErrorResponse{Error: err.Error()}
	}
	return http.StatusOK, CaptchaAnswerResponse{Answer: stored.Answer}
}

func randomFourDigits() string {
	if n, err := crand.Int(crand.Reader, big.NewInt(10000)); err == nil {
		return fmt.Sprintf("%04d", n.Int64())
	}
	return fmt.Sprintf("%04d", mrand.IntN(10000))
}

func (s *Service) handleCaptchaGet(id string) (int, any) {
	if id == "" {
		return http.StatusBadRequest, ErrorResponse{Error: "thiếu tham số id"}
	}
	rec, ok := s.store.Get(id)
	if !ok {
		return http.StatusNotFound, ErrorResponse{Error: "không tìm thấy id"}
	}
	return http.StatusOK, CaptchaAnswerResponse{Answer: rec.Answer}
}

func (s *Service) readLimitedBody(w http.ResponseWriter, r *http.Request, maxBytes int) ([]byte, bool) {
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBytes)+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "Không thể đọc request body."})
		return nil, false
	}
	if len(bodyBytes) > maxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, ErrorResponse{Error: "dung lượng body vượt quá giới hạn cho phép"})
		return nil, false
	}
	return bodyBytes, true
}

func decodeLambdaBody(body string, isBase64Encoded bool) ([]byte, error) {
	if !isBase64Encoded {
		return []byte(body), nil
	}
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil, errors.New("body Base64 không hợp lệ")
	}
	return decoded, nil
}

func (s *Service) isAuthorized(headerKey string, queryKeys ...string) bool {
	if s.cfg.APIKey == "" {
		return true
	}
	candidate := strings.TrimSpace(headerKey)
	if candidate == "" {
		for _, qk := range queryKeys {
			if t := strings.TrimSpace(qk); t != "" {
				candidate = t
				break
			}
		}
	}
	if candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.cfg.APIKey)) == 1
}

func parseQueryOptions(query map[string]string) ocr.Options {
	if len(query) == 0 {
		return ocr.Options{}
	}
	psm, _ := strconv.Atoi(strings.TrimSpace(query["psm"]))
	return ocr.Options{
		Lang: strings.TrimSpace(query["lang"]),
		PSM:  psm,
	}
}

func mapErrorStatus(err error) int {
	switch {
	case errors.Is(err, ocr.ErrImageTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ocr.ErrEmptyImage), errors.Is(err, ocr.ErrInvalidImage):
		return http.StatusBadRequest
	case errors.Is(err, ocr.ErrEngineUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func headerCaseInsensitive(headers map[string]string, targetLower string) string {
	for k, v := range headers {
		if strings.ToLower(k) == targetLower {
			return v
		}
	}
	return ""
}

func jsonV2Response(statusCode int, body any) events.APIGatewayV2HTTPResponse {
	resp := events.APIGatewayV2HTTPResponse{
		StatusCode: statusCode,
		Headers: map[string]string{
			"Content-Type": "application/json; charset=utf-8",
		},
	}
	if body != nil {
		b, _ := json.Marshal(body)
		resp.Body = string(b)
	}
	return resp
}

func statusV2Response(statusCode int, body any) events.APIGatewayV2HTTPResponse {
	if body == nil {
		return events.APIGatewayV2HTTPResponse{StatusCode: statusCode}
	}
	return jsonV2Response(statusCode, body)
}

func writeStatusJSON(w http.ResponseWriter, statusCode int, body any) {
	if body == nil {
		w.WriteHeader(statusCode)
		return
	}
	writeJSON(w, statusCode, body)
}

func writeJSON(w http.ResponseWriter, statusCode int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}
