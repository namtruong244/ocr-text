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
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"ocr-lambda-go/internal/ocr"
)

const test1x1PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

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

	// Đã tự giải hết nên /pending phải trả mảng rỗng []
	pRec := httptest.NewRecorder()
	svc.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "/pending?key=abc123", nil))
	if pRec.Code != http.StatusOK || strings.TrimSpace(pRec.Body.String()) != "[]" {
		t.Fatalf("/pending expected [], got %d: %q", pRec.Code, pRec.Body.String())
	}
}

func TestCaptchaAPI_ManualFlowIdempotencyAndRules(t *testing.T) {
	svc := NewService(Config{
		APIKey:              "abc123",
		MaxImageBytes:       2 * 1024 * 1024,
		OCRTimeout:          5 * time.Second,
		CaptchaTTL:          10 * time.Minute,
		CaptchaMaxBodyBytes: DefaultCaptchaMaxBodyBytes,
	}, noopEngine{})

	// 1. POST ảnh 1x1 (OCR không giải được) -> 202 với body trống
	body := `{"id":"test-1","nick":"<script>thu</script>","prompt":"Nhập mã","image":"` + test1x1PNG + `"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/captcha?key=abc123", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("POST pending expected 202 empty body, got %d len=%d (%q)", rec.Code, rec.Body.Len(), rec.Body.String())
	}

	// 2. GET trước khi giải -> 204 với body trống
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/captcha?key=abc123&id=test-1", nil))
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("GET before answer expected 204 empty, got %d len=%d", rec.Code, rec.Body.Len())
	}

	// 3. POST trùng id khi đang chờ -> vẫn 202, không tạo bản ghi thứ 2
	bodyDup := `{"id":"test-1","nick":"other","prompt":"other","image":"` + test1x1PNG + `"}`
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/captcha?key=abc123", strings.NewReader(bodyDup)))
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("dup POST pending expected 202 empty, got %d", rec.Code)
	}

	// 4. GET /pending phải có đúng 1 mục với nick gốc
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pending?key=abc123", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /pending expected 200, got %d", rec.Code)
	}
	var pending []PendingCaptcha
	if err := json.Unmarshal(rec.Body.Bytes(), &pending); err != nil {
		t.Fatalf("unmarshal /pending: %v", err)
	}
	if len(pending) != 1 || pending[0].ID != "test-1" || pending[0].Nick != "<script>thu</script>" || pending[0].Age < 0 {
		t.Fatalf("/pending sai: %+v", pending)
	}

	// 5. Validation POST /answer
	badAnswers := []struct {
		body string
		code int
	}{
		{`{"id":"test-1","answer":"   "}`, http.StatusBadRequest},
		{`{"id":"test-1","answer":"` + strings.Repeat("a", 65) + `"}`, http.StatusBadRequest},
		{`{"id":"unknown","answer":"1234"}`, http.StatusNotFound},
		{`{"id":"","answer":"1234"}`, http.StatusBadRequest},
	}
	for _, tc := range badAnswers {
		rec = httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/answer?key=abc123", strings.NewReader(tc.body)))
		if rec.Code != tc.code {
			t.Errorf("POST /answer %s expected %d, got %d: %s", tc.body, tc.code, rec.Code, rec.Body.String())
		}
	}

	// 6. Gửi answer có khoảng trắng đầu/cuối & phân biệt hoa/thường & ký tự '{'
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/answer?key=abc123", strings.NewReader(`{"id":"test-1","answer":"  {AbC9  "}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer valid expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. GET sau khi giải nhiều lần vẫn trả 200 + cùng kết quả (không xóa)
	for i := 0; i < 3; i++ {
		rec = httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/captcha?key=abc123&id=test-1", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET#%d expected 200, got %d", i, rec.Code)
		}
		var ans CaptchaAnswerResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &ans)
		if ans.Answer != "{AbC9" {
			t.Fatalf("GET#%d answer = %q, muốn %q", i, ans.Answer, "{AbC9")
		}
	}

	// 8. POST lại cùng id sau khi đã giải KHÔNG được làm mất kết quả
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/captcha?key=abc123", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("dup POST after answer expected 200, got %d", rec.Code)
	}
	var ans CaptchaAnswerResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &ans)
	if ans.Answer != "{AbC9" {
		t.Fatalf("dup POST after answer lost result: %+v", ans)
	}

	// 9. GET id không tồn tại -> 404; thiếu id -> 400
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

	// 10. Đủ 64 ký tự Unicode vẫn hợp lệ
	body2 := `{"id":"test-64","nick":"n","prompt":"p","image":"` + test1x1PNG + `"}`
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/captcha?key=abc123", strings.NewReader(body2)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST test-64 expected 202, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	ans64 := strings.Repeat("á", 64)
	p64, _ := json.Marshal(AnswerPostRequest{ID: "test-64", Answer: ans64})
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/answer?key=abc123", bytes.NewReader(p64)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer 64 unicode runes expected 200, got %d: %s", rec.Code, rec.Body.String())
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
		{http.MethodGet, "/pending", ""},
		{http.MethodPost, "/answer", `{"id":"1","answer":"1234"}`},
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

	// Đúng key trên GET / -> 200 HTML
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?key=secret-xyz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Captcha đang chờ giải") {
		t.Fatalf("GET / with valid key failed: %d", rec.Code)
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

	if _, created, err := st1.CreateIfAbsent(CaptchaRecord{ID: "p1", Nick: "n1", Image: test1x1PNG}); err != nil || !created {
		t.Fatalf("CreateIfAbsent p1: created=%v err=%v", created, err)
	}
	if _, _, err := st1.CreateIfAbsent(CaptchaRecord{ID: "a1", Nick: "n2", Image: test1x1PNG, Answer: "9360"}); err != nil {
		t.Fatalf("CreateIfAbsent a1: %v", err)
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
	pending := st2.ListPending()
	if len(pending) != 1 || pending[0].ID != "p1" || pending[0].Age != 300 {
		t.Fatalf("sau restart pending sai: %+v", pending)
	}

	// Sau 10 phút -> hết hạn TTL và bị xóa.
	cur = now.Add(10 * time.Minute)
	if _, ok := st2.Get("p1"); ok {
		t.Fatalf("p1 phải hết hạn sau 10 phút")
	}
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

	jsonBody := `{"id":"lam-1","nick":"u","prompt":"p","image":"` + test1x1PNG + `"}`
	res, err := svc.HandleLambdaV2(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/captcha",
		QueryStringParameters: map[string]string{"key": "k1"},
		Body:                  base64.StdEncoding.EncodeToString([]byte(jsonBody)),
		IsBase64Encoded:       true,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodPost},
		},
	})
	if err != nil || res.StatusCode != http.StatusAccepted || res.Body != "" {
		t.Fatalf("Lambda POST /captcha failed: %+v err=%v", res, err)
	}

	res, err = svc.HandleLambdaV2(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/captcha",
		QueryStringParameters: map[string]string{"key": "k1", "id": "lam-1"},
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodGet},
		},
	})
	if err != nil || res.StatusCode != http.StatusNoContent || res.Body != "" {
		t.Fatalf("Lambda GET pending /captcha failed: %+v err=%v", res, err)
	}

	res, err = svc.HandleLambdaV2(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/answer",
		QueryStringParameters: map[string]string{"key": "k1"},
		Body:                  `{"id":"lam-1","answer":"5678"}`,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodPost},
		},
	})
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("Lambda POST /answer failed: %+v err=%v", res, err)
	}

	res, err = svc.HandleLambdaV2(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/captcha",
		QueryStringParameters: map[string]string{"key": "k1", "id": "lam-1"},
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodGet},
		},
	})
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("Lambda GET answered /captcha failed: %+v err=%v", res, err)
	}
	var ans CaptchaAnswerResponse
	_ = json.Unmarshal([]byte(res.Body), &ans)
	if ans.Answer != "5678" {
		t.Fatalf("Lambda answer = %q, muốn 5678", ans.Answer)
	}
}
