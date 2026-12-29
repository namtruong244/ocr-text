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
var service = handler.NewService(
	handler.LoadConfigFromEnv(),
	ocr.NewTesseractCLIEngineFromEnv(),
)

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
	log.Printf("Local Go OCR API listening on http://%s", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}
