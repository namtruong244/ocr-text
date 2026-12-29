package handler_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"ocr-lambda-go/internal/handler"
	"ocr-lambda-go/internal/ocr"
)

type stubOCREngine struct {
	text         string
	receivedSize int
}

func (s *stubOCREngine) Name() string { return "stub-tesseract" }

func (s *stubOCREngine) Recognize(_ context.Context, grayPNG []byte, _ ocr.Options) (string, error) {
	s.receivedSize = len(grayPNG)
	// Xác minh ảnh đầu vào đã được chuẩn hóa thành PNG hợp lệ
	cfg, format, err := image.DecodeConfig(bytes.NewReader(grayPNG))
	if err != nil {
		return "", err
	}
	if format != "png" {
		return "", ocr.ErrInvalidImage
	}
	// Ảnh nhỏ chiều cao < 64px sẽ được tự động phóng 2x lên >= 64px
	if cfg.Height < 64 {
		return "", errorsNew("ảnh nhỏ chưa được scale lên ngưỡng tối ưu >= 64px")
	}
	return s.text, nil
}

type simpleErr string

func (e simpleErr) Error() string { return string(e) }
func errorsNew(s string) error    { return simpleErr(s) }

func makeSmallSamplePNG(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Chấm vài pixel chữ giả lập trên nền trong suốt
	for x := 5; x < w-5; x++ {
		img.Set(x, h/2, color.NRGBA{R: 10, G: 10, B: 10, A: 255})
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestLambdaFunctionURL_Base64JSON(t *testing.T) {
	engine := &stubOCREngine{text: "ORDER #1042\nTOTAL 85000 VND"}
	svc := handler.NewService(handler.Config{
		APIKey:        "my-key",
		MaxImageBytes: 1024 * 1024,
		OCRTimeout:    5 * time.Second,
	}, engine)

	sample := makeSmallSamplePNG(120, 40) // chiều cao 40px -> sẽ tự upscale 2x thành 240x80
	bodyBytes, _ := json.Marshal(handler.OCRRequest{
		ImageBase64: "data:image/png;base64," + base64.StdEncoding.EncodeToString(sample),
		Lang:        "eng",
		PSM:         6,
	})

	req := events.APIGatewayV2HTTPRequest{
		RawPath: "/api/v1/ocr",
		Headers: map[string]string{
			"Content-Type": "application/json",
			"X-API-Key":    "my-key",
		},
		Body: string(bodyBytes),
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
				Method: http.MethodPost,
			},
		},
	}

	res, err := svc.HandleLambdaV2(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected lambda error: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", res.StatusCode, res.Body)
	}

	var parsed handler.OCRResponse
	if err := json.Unmarshal([]byte(res.Body), &parsed); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if parsed.ImageWidth != 120 || parsed.ImageHeight != 40 {
		t.Fatalf("unexpected original dimensions: %dx%d", parsed.ImageWidth, parsed.ImageHeight)
	}
	if parsed.LineCount != 2 || parsed.FullText != "ORDER #1042\nTOTAL 85000 VND" {
		t.Fatalf("unexpected OCR output: %+v", parsed)
	}
}

func TestLambdaFunctionURL_DirectBinaryImage(t *testing.T) {
	engine := &stubOCREngine{text: "SKU-9981"}
	svc := handler.NewService(handler.Config{
		MaxImageBytes: 1024 * 1024,
		OCRTimeout:    5 * time.Second,
	}, engine)

	sample := makeSmallSamplePNG(100, 36)
	req := events.APIGatewayV2HTTPRequest{
		RawPath:         "/api/v1/ocr",
		Headers:         map[string]string{"content-type": "image/png"},
		Body:            base64.StdEncoding.EncodeToString(sample),
		IsBase64Encoded: true,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodPost},
		},
	}

	res, err := svc.HandleLambdaV2(context.Background(), req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d (%v): %s", res.StatusCode, err, res.Body)
	}
}

func TestAuthAndValidationErrors_LocalHTTP(t *testing.T) {
	engine := &stubOCREngine{text: "OK"}
	svc := handler.NewService(handler.Config{
		APIKey:        "secret-123",
		MaxImageBytes: 128,
		OCRTimeout:    5 * time.Second,
	}, engine)

	// 1. Health check không cần API key
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health expected 200, got %d", rec.Code)
	}

	// 2. Sai API key -> 401
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ocr", bytes.NewBufferString(`{"image_base64":"YWJj"}`))
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// 3. Dữ liệu không phải ảnh -> 400
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/ocr", bytes.NewBufferString(`{"image_base64":"bm90LWFuLWltYWdl"}`))
	req.Header.Set("X-API-Key", "secret-123")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Ảnh vượt ngưỡng 128 bytes -> 413
	bigPNG := makeSmallSamplePNG(200, 100)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/ocr", bytes.NewReader(bigPNG))
	req.Header.Set("X-API-Key", "secret-123")
	req.Header.Set("Content-Type", "image/png")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRealTesseractEndToEnd(t *testing.T) {
	realEngine := ocr.NewTesseractCLIEngineFromEnv()
	if realEngine.BinaryPath == "" {
		t.Skip("Tesseract chưa được cài đặt trên máy")
	}

	img := image.NewRGBA(image.Rect(0, 0, 180, 44))
	for y := 0; y < 44; y++ {
		for x := 0; x < 180; x++ {
			img.Set(x, y, color.White)
		}
	}
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(color.Black),
		Face: basicfont.Face7x13,
		Dot:  fixed.P(16, 26),
	}
	d.DrawString("ORDER 2026")

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)

	svc := handler.NewService(handler.Config{
		MaxImageBytes: 2 * 1024 * 1024,
		OCRTimeout:    10 * time.Second,
	}, realEngine)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ocr?lang=eng&psm=7", bytes.NewReader(buf.Bytes()))
	req.Header.Set("Content-Type", "image/png")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from real Tesseract, got %d: %s", rec.Code, rec.Body.String())
	}

	var parsed handler.OCRResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	t.Logf("Real Tesseract recognized: %q in %.2f ms", parsed.FullText, parsed.ProcessingMs)
	if parsed.FullText == "" {
		t.Fatalf("expected non-empty OCR text from real Tesseract")
	}
}

func TestConstrainedMode_RealExamplesAndModes(t *testing.T) {
	// Engine stub trả chuỗi cố định để chứng minh mode=auto/constrained trên ảnh mẫu
	// không phụ thuộc vào Tesseract thô, còn mode=raw thì vẫn đi qua engine như cũ.
	engine := &stubOCREngine{text: "RAW-ENGINE-TEXT"}
	svc := handler.NewService(handler.Config{
		MaxImageBytes: 2 * 1024 * 1024,
		OCRTimeout:    5 * time.Second,
	}, engine)

	examplesDir := filepath.Join("..", "..", "example")
	labelsRaw, err := os.ReadFile(filepath.Join(examplesDir, "labels.json"))
	if err != nil {
		t.Fatalf("đọc labels.json: %v", err)
	}
	var labels map[string]string
	if err := json.Unmarshal(labelsRaw, &labels); err != nil {
		t.Fatalf("parse labels.json: %v", err)
	}

	for name, want := range labels {
		raw, err := os.ReadFile(filepath.Join(examplesDir, name))
		if err != nil {
			t.Fatalf("đọc %s: %v", name, err)
		}

		// mode=auto (mặc định) phải trả đúng digits/word/confidence
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ocr", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "image/png")
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s auto: HTTP %d: %s", name, rec.Code, rec.Body.String())
		}
		var parsed handler.OCRResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("%s auto unmarshal: %v", name, err)
		}
		if parsed.FullText != want || parsed.Digits == "" || parsed.Word == "" || parsed.Confidence < 0.85 || parsed.LowConfidence {
			t.Fatalf("%s auto: kết quả sai %+v (muốn %q)", name, parsed, want)
		}
	}

	// JSON request với mode=constrained
	mau1, err := os.ReadFile(filepath.Join(examplesDir, "mau1.png"))
	if err != nil {
		t.Fatalf("đọc mau1.png: %v", err)
	}
	body, _ := json.Marshal(handler.OCRRequest{
		ImageBase64: base64.StdEncoding.EncodeToString(mau1),
		Mode:        handler.ModeConstrained,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ocr", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("json constrained: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var parsed handler.OCRResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	if parsed.FullText != "936 không" || parsed.Digits != "936" || parsed.Word != "không" {
		t.Fatalf("json constrained sai: %+v", parsed)
	}

	// mode=raw phải bỏ qua constrained và trả thẳng từ engine stub
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/ocr?mode=raw", bytes.NewReader(mau1))
	req.Header.Set("Content-Type", "image/png")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("raw: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	parsed = handler.OCRResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	if parsed.FullText != "RAW-ENGINE-TEXT" || parsed.Digits != "" || parsed.Word != "" {
		t.Fatalf("mode=raw sai: %+v", parsed)
	}

	// mode không hợp lệ -> HTTP 400
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/ocr?mode=invalid", bytes.NewReader(mau1))
	req.Header.Set("Content-Type", "image/png")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mode invalid phải trả 400, nhận %d: %s", rec.Code, rec.Body.String())
	}
}
