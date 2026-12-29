package handler

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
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
)

type Config struct {
	APIKey        string
	MaxImageBytes int
	OCRTimeout    time.Duration
	DefaultMode   string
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
	mode := normalizeMode(os.Getenv("OCR_MODE"))
	if mode == "" {
		mode = ModeAuto
	}
	return Config{
		APIKey:        strings.TrimSpace(os.Getenv("OCR_API_KEY")),
		MaxImageBytes: maxBytes,
		OCRTimeout:    time.Duration(timeoutSec) * time.Second,
		DefaultMode:   mode,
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

type Service struct {
	cfg    Config
	engine ocr.Engine
}

func NewService(cfg Config, engine ocr.Engine) *Service {
	return &Service{cfg: cfg, engine: engine}
}

const demoHTML = `<!DOCTYPE html>
<html lang="vi">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Go Serverless OCR Tool</title>
  <style>
    :root { color-scheme: light dark; font-family: system-ui, -apple-system, sans-serif; }
    body { max-width: 820px; margin: 2rem auto; padding: 0 1rem; line-height: 1.5; }
    .card { border: 1px solid #8884; border-radius: 10px; padding: 1.25rem; margin-bottom: 1.25rem; }
    .row { display: flex; gap: 0.75rem; flex-wrap: wrap; align-items: center; margin-top: 0.75rem; }
    button { padding: 0.55rem 1.1rem; border-radius: 6px; border: none; background: #2563eb; color: #fff; cursor: pointer; font-weight: 600; }
    button:disabled { opacity: 0.5; cursor: not-allowed; }
    input[type="text"], select { padding: 0.45rem 0.6rem; border-radius: 6px; border: 1px solid #8886; }
    pre { background: #111827; color: #e5e7eb; padding: 1rem; border-radius: 8px; overflow-x: auto; white-space: pre-wrap; }
    .meta { font-size: 0.9rem; opacity: 0.8; }
  </style>
</head>
<body>
  <h1>Go Serverless OCR Tool</h1>
  <p class="meta">Đang chạy cùng mã nguồn Go với AWS Lambda (<code>POST /api/v1/ocr</code> | <code>GET /health</code>).</p>
  <div class="card">
    <h3>Thử nghiệm trích xuất văn bản</h3>
    <div class="row">
      <input type="file" id="fileInput" accept="image/png,image/jpeg,image/webp,image/bmp,image/tiff,image/gif" />
      <label>Lang:
        <select id="langSelect">
          <option value="vie+eng" selected>vie+eng</option>
          <option value="vie">vie</option>
          <option value="eng">eng</option>
        </select>
      </label>
      <label>PSM:
        <select id="psmSelect">
          <option value="7" selected>7 (Một dòng chữ)</option>
          <option value="6">6 (Khối chữ chuẩn)</option>
          <option value="3">3 (Trang tài liệu tự động)</option>
        </select>
      </label>
      <label>Mode:
        <select id="modeSelect">
          <option value="auto" selected>auto (tự động)</option>
          <option value="constrained">constrained (3 số + từ)</option>
          <option value="raw">raw (Tesseract thô)</option>
        </select>
      </label>
      <input type="text" id="apiKey" placeholder="API Key (nếu bật)" />
      <button id="submitBtn">Nhận dạng OCR</button>
    </div>
  </div>
  <div class="card">
    <h3>Kết quả văn bản</h3>
    <p id="stats" class="meta">Chưa gửi ảnh.</p>
    <pre id="textOutput">(Văn bản nhận dạng sẽ hiển thị ở đây)</pre>
    <h4>JSON phản hồi</h4>
    <pre id="jsonOutput">{}</pre>
  </div>
  <script>
    const btn = document.getElementById('submitBtn');
    btn.addEventListener('click', async () => {
      const fileInput = document.getElementById('fileInput');
      if (!fileInput.files.length) {
        alert('Vui lòng chọn một file ảnh.');
        return;
      }
      const file = fileInput.files[0];
      const lang = encodeURIComponent(document.getElementById('langSelect').value);
      const psm = encodeURIComponent(document.getElementById('psmSelect').value);
      const mode = encodeURIComponent(document.getElementById('modeSelect').value);
      const headers = { 'Content-Type': file.type || 'application/octet-stream' };
      const key = document.getElementById('apiKey').value.trim();
      if (key) headers['X-API-Key'] = key;

      btn.disabled = true;
      document.getElementById('stats').textContent = 'Đang xử lý...';
      try {
        const res = await fetch('/api/v1/ocr?lang=' + lang + '&psm=' + psm + '&mode=' + mode, {
          method: 'POST',
          headers,
          body: file
        });
        const data = await res.json();
        if (!res.ok) {
          document.getElementById('stats').textContent = 'Lỗi HTTP ' + res.status;
          document.getElementById('textOutput').textContent = data.error || JSON.stringify(data);
          document.getElementById('jsonOutput').textContent = JSON.stringify(data, null, 2);
          return;
        }
        let extra = '';
        if (data.digits || data.word) {
          extra += ' | Số: ' + (data.digits || '-') + ' | Từ: ' + (data.word || '-');
        }
        if (typeof data.confidence === 'number') {
          extra += ' | Độ tin cậy: ' + (data.confidence * 100).toFixed(1) + '%';
        }
        if (data.low_confidence) {
          extra += ' [low_confidence]';
        }
        document.getElementById('stats').textContent =
          'Engine: ' + data.engine + ' | Định dạng: ' + data.image_format +
          ' (' + data.image_width + 'x' + data.image_height + 'px) | Số dòng: ' +
          data.line_count + ' | Thời gian: ' + data.processing_ms + ' ms' + extra;
        document.getElementById('textOutput').textContent = data.full_text || '(Không phát hiện chữ)';
        document.getElementById('jsonOutput').textContent = JSON.stringify(data, null, 2);
      } catch (err) {
        document.getElementById('stats').textContent = 'Lỗi kết nối: ' + err.message;
      } finally {
        btn.disabled = false;
      }
    });
  </script>
</body>
</html>`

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

	if method == http.MethodGet && path == "/" {
		return events.APIGatewayV2HTTPResponse{
			StatusCode: http.StatusOK,
			Headers:    map[string]string{"Content-Type": "text/html; charset=utf-8"},
			Body:       demoHTML,
		}, nil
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

	if !s.isAuthorized(headerCaseInsensitive(req.Headers, "x-api-key"), req.QueryStringParameters["api_key"]) {
		return jsonV2Response(http.StatusUnauthorized, ErrorResponse{Error: "API key không hợp lệ hoặc bị thiếu."}), nil
	}

	if method != http.MethodPost || (path != "/api/v1/ocr" && path != "/ocr") {
		return jsonV2Response(http.StatusNotFound, ErrorResponse{Error: "Không tìm thấy endpoint. Hãy gọi POST /api/v1/ocr hoặc GET /health."}), nil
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
	if r.Method == http.MethodGet && r.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, demoHTML)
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

	if !s.isAuthorized(r.Header.Get("X-API-Key"), r.URL.Query().Get("api_key")) {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "API key không hợp lệ hoặc bị thiếu."})
		return
	}

	if r.Method != http.MethodPost || (r.URL.Path != "/api/v1/ocr" && r.URL.Path != "/ocr") {
		writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "Không tìm thấy endpoint. Hãy gọi POST /api/v1/ocr hoặc GET /health."})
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

func (s *Service) isAuthorized(headerKey, queryKey string) bool {
	if s.cfg.APIKey == "" {
		return true
	}
	candidate := strings.TrimSpace(headerKey)
	if candidate == "" {
		candidate = strings.TrimSpace(queryKey)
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

func writeJSON(w http.ResponseWriter, statusCode int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}
