package main

import (
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/lambda"

	"ocr-lambda-go/internal/handler"
	"ocr-lambda-go/internal/ocr"
)

// Khởi tạo 1 lần ở global scope để tái sử dụng cho các lần gọi warm invocation trên AWS Lambda.
var service = initService()

func initService() *handler.Service {
	cfg := handler.LoadConfigFromEnv()
	store, err := handler.NewCaptchaStore(cfg.CaptchaTTL, cfg.CaptchaStorePath)
	if err != nil {
		log.Fatalf("không thể khởi tạo captcha store: %v", err)
	}
	return handler.NewServiceWithStore(cfg, ocr.NewTesseractCLIEngineFromEnv(), store)
}

func main() {
	if os.Getenv("AWS_LAMBDA_RUNTIME_API") != "" {
		lambda.Start(service.HandleLambdaV2)
		return
	}

	addr := strings.TrimSpace(os.Getenv("ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           service,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	keySuffix := ""
	if strings.TrimSpace(os.Getenv("OCR_API_KEY")) != "" {
		keySuffix = "?key=<OCR_API_KEY>"
	}
	log.Printf("Local Go OCR & Captcha API listening on http://%s", addr)
	log.Printf("  Game endpoint : http://%s/captcha%s", addr, keySuffix)
	log.Printf("  OCR endpoint  : http://%s/api/v1/ocr%s", addr, keySuffix)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}
