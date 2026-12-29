package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"ocr-lambda-go/internal/ocr"
)

const test1x1PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

var fourDigitsRegex = regexp.MustCompile(`^[0-9]{4}$`)

type noopEngine struct{}

func (noopEngine) Name() string { return "noop" }
func (noopEngine) Recognize(_ context.Context, _ []byte, _ ocr.Options) (string, error) {
	return "", nil
}

func TestCaptchaAPI_AutoSolveRealExamples(t *testing.T) {
	svc := NewService(Config{
		APIKey:              "abc123",
		MaxImageBytes:       2 * 1024 * 1024,
		OCRTimeout:          5 * time.Second,
		CaptchaTTL:          10 * time.Minute,
		CaptchaMaxBodyBytes: DefaultCaptchaMaxBodyBytes,
	}, noopEngine{})

	wantPins := map[string]string{
		"mau1.png": "9360",
		"mau2.png": "1619",
		"mau3.png": "7065",
		"mau4.png": "8445",
		"mau5.png": "2799",
	}

	examplesDir := filepath.Join("..", "..", "example")
	for file, wantPin := range wantPins {
		raw, err := os.ReadFile(filepath.Join(examplesDir, file))
		if err != nil {
			t.Fatalf("đọc %s: %v", file, err)
		}
		payload, _ := json.Marshal(CaptchaPostRequest{
			ID:     "id-" + file,
			Nick:   "nick-test",
			Prompt: "Mời nhập mã pin :",
			Image:  base64.StdEncoding.EncodeToString(raw),
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/captcha?key=abc123", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		svc.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d: %s", file, rec.Code, rec.Body.String())
		}
		var ans CaptchaAnswerResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil {
			t.Fatalf("%s: unmarshal: %v", file, err)
		}
		if ans.Answer != wantPin {
			t.Fatalf("%s: answer = %q, muốn %q", file, ans.Answer, wantPin)
		}

		// GET lại vẫn trả đúng 4 chữ số đó
		gRec := httptest.NewRecorder()
		gReq := httptest.NewRequest(http.MethodGet, "/captcha?key=abc123&id=id-"+file, nil)
		svc.ServeHTTP(gRec, gReq)
		if gRec.Code != http.StatusOK {
			t.Fatalf("%s GET: expected 200, got %d", file, gRec.Code)
		}
		var gAns CaptchaAnswerResponse
		_ = json.Unmarshal(gRec.Body.Bytes(), &gAns)
		if gAns.Answer != wantPin {
			t.Fatalf("%s GET: answer = %q, muốn %q", file, gAns.Answer, wantPin)
		}
	}
}

func TestCaptchaAPI_FallbackRandom4DigitsAndRemovedEndpoints(t *testing.T) {
	svc := NewService(Config{
		APIKey:              "abc123",
		MaxImageBytes:       2 * 1024 * 1024,
		OCRTimeout:          5 * time.Second,
		CaptchaTTL:          10 * time.Minute,
		CaptchaMaxBodyBytes: DefaultCaptchaMaxBodyBytes,
	}, noopEngine{})

	// 1. POST ảnh 1x1 (OCR không giải được) -> trả ngay 200 kèm 4 chữ số ngẫu nhiên
	body := `{"id":"test-1","nick":"thu","prompt":"Nhập mã","image":"` + test1x1PNG + `"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/captcha?key=abc123", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST fallback expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var firstAns CaptchaAnswerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &firstAns); err != nil {
		t.Fatalf("unmarshal fallback response: %v", err)
	}
	if !fourDigitsRegex.MatchString(firstAns.Answer) {
		t.Fatalf("fallback answer phải gồm đúng 4 chữ số, nhận %q", firstAns.Answer)
	}

	// 2. GET cùng id nhiều lần vẫn trả 200 + cùng 4 chữ số đó
	for i := 0; i < 3; i++ {
		rec = httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/captcha?key=abc123&id=test-1", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET#%d expected 200, got %d", i, rec.Code)
		}
		var ans CaptchaAnswerResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &ans)
		if ans.Answer != firstAns.Answer {
			t.Fatalf("GET#%d answer = %q, muốn %q", i, ans.Answer, firstAns.Answer)
		}
	}

	// 3. POST trùng id phải giữ nguyên kết quả 4 chữ số đã cấp (idempotent)
	bodyDup := `{"id":"test-1","nick":"other","prompt":"other","image":"` + test1x1PNG + `"}`
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/captcha?key=abc123", strings.NewReader(bodyDup)))
	if rec.Code != http.StatusOK {
		t.Fatalf("dup POST expected 200, got %d", rec.Code)
	}
	var dupAns CaptchaAnswerResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &dupAns)
	if dupAns.Answer != firstAns.Answer {
		t.Fatalf("dup POST đổi kết quả: %q != %q", dupAns.Answer, firstAns.Answer)
	}

	// 4. GET id không tồn tại -> 404; thiếu id -> 400
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/captcha?key=abc123&id=nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing id expected 404, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/captcha?key=abc123", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET empty id expected 400, got %d", rec.Code)
	}

	// 5. Các endpoint giao diện web và giải tay đã gỡ bỏ -> 404
	removed := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/?key=abc123", ""},
		{http.MethodGet, "/pending?key=abc123", ""},
		{http.MethodPost, "/answer?key=abc123", `{"id":"test-1","answer":"1234"}`},
	}
	for _, ep := range removed {
		rec = httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body)))
		if rec.Code != http.StatusNotFound {
			t.Errorf("removed endpoint %s %s expected 404, got %d", ep.method, ep.path, rec.Code)
		}
	}
}

func TestCaptchaAPI_AuthAndBodyLimit(t *testing.T) {
	svc := NewService(Config{
		APIKey:              "secret-xyz",
		MaxImageBytes:       2 * 1024 * 1024,
		OCRTimeout:          5 * time.Second,
		CaptchaTTL:          10 * time.Minute,
		CaptchaMaxBodyBytes: 256, // nhỏ để test 413 nhanh
	}, noopEngine{})

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/", ""},
		{http.MethodPost, "/captcha", `{"id":"1","image":"` + test1x1PNG + `"}`},
		{http.MethodGet, "/captcha?id=1", ""},
	}
	for _, ep := range endpoints {
		// Thiếu key -> 401
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without key expected 401, got %d", ep.method, ep.path, rec.Code)
		}
		// Sai key -> 401
		sep := "?"
		if strings.Contains(ep.path, "?") {
			sep = "&"
		}
		rec = httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(ep.method, ep.path+sep+"key=wrong", strings.NewReader(ep.body)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s wrong key expected 401, got %d", ep.method, ep.path, rec.Code)
		}
	}

	// Đúng key trên GET / -> 404 (đã bỏ Web UI)
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?key=secret-xyz", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET / with valid key expected 404, got %d", rec.Code)
	}

	// /health vẫn mở không cần key
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/health expected 200, got %d", rec.Code)
	}

	// Body vượt giới hạn -> 413
	bigBody := `{"id":"1","nick":"` + strings.Repeat("x", 300) + `","image":"` + test1x1PNG + `"}`
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/captcha?key=secret-xyz", strings.NewReader(bigBody)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST /captcha expected 413, got %d", rec.Code)
	}
}

func TestCaptchaStore_PersistenceAndTTL(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "captchas.json")
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)

	st1, err := newCaptchaStoreWithClock(10*time.Minute, storePath, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewCaptchaStore 1: %v", err)
	}

	if _, created, err := st1.CreateIfAbsent(CaptchaRecord{ID: "a1", Answer: "9360"}); err != nil || !created {
		t.Fatalf("CreateIfAbsent a1: created=%v err=%v", created, err)
	}

	// Mô phỏng restart server: tạo store mới đọc từ file.
	cur := now.Add(5 * time.Minute)
	st2, err := newCaptchaStoreWithClock(10*time.Minute, storePath, func() time.Time { return cur })
	if err != nil {
		t.Fatalf("NewCaptchaStore 2: %v", err)
	}
	if rec, ok := st2.Get("a1"); !ok || rec.Answer != "9360" {
		t.Fatalf("sau restart mất a1: ok=%v rec=%+v", ok, rec)
	}

	// Sau 10 phút -> hết hạn TTL và bị xóa.
	cur = now.Add(10 * time.Minute)
	if _, ok := st2.Get("a1"); ok {
		t.Fatalf("a1 phải hết hạn sau 10 phút")
	}
}

func TestCaptchaAPI_LambdaV2Parity(t *testing.T) {
	svc := NewService(Config{
		APIKey:              "k1",
		MaxImageBytes:       2 * 1024 * 1024,
		OCRTimeout:          5 * time.Second,
		CaptchaTTL:          10 * time.Minute,
		CaptchaMaxBodyBytes: DefaultCaptchaMaxBodyBytes,
	}, noopEngine{})

	// 1. GET / trên Lambda trả 404 (đã bỏ Web UI)
	res, err := svc.HandleLambdaV2(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/",
		QueryStringParameters: map[string]string{"key": "k1"},
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodGet},
		},
	})
	if err != nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("Lambda GET / expected 404, got %+v err=%v", res, err)
	}

	// 2. POST /captcha với ảnh 1x1 không giải được -> trả ngay 200 kèm 4 chữ số ngẫu nhiên
	jsonBody := `{"id":"lam-1","nick":"u","prompt":"p","image":"` + test1x1PNG + `"}`
	res, err = svc.HandleLambdaV2(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/captcha",
		QueryStringParameters: map[string]string{"key": "k1"},
		Body:                  base64.StdEncoding.EncodeToString([]byte(jsonBody)),
		IsBase64Encoded:       true,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodPost},
		},
	})
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("Lambda POST /captcha expected 200, got %+v err=%v", res, err)
	}
	var postAns CaptchaAnswerResponse
	if err := json.Unmarshal([]byte(res.Body), &postAns); err != nil {
		t.Fatalf("Lambda POST unmarshal: %v", err)
	}
	if !fourDigitsRegex.MatchString(postAns.Answer) {
		t.Fatalf("Lambda POST fallback answer = %q, muốn 4 chữ số", postAns.Answer)
	}

	// 3. GET /captcha?id=lam-1 trả đúng 4 chữ số đó
	res, err = svc.HandleLambdaV2(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/captcha",
		QueryStringParameters: map[string]string{"key": "k1", "id": "lam-1"},
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodGet},
		},
	})
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("Lambda GET /captcha failed: %+v err=%v", res, err)
	}
	var getAns CaptchaAnswerResponse
	_ = json.Unmarshal([]byte(res.Body), &getAns)
	if getAns.Answer != postAns.Answer {
		t.Fatalf("Lambda GET answer = %q, muốn %q", getAns.Answer, postAns.Answer)
	}
}
