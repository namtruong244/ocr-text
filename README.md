# Go Serverless OCR API – Tối ưu chi phí \$0 trên AWS Lambda

Dự án viết bằng **Go (`CGO_ENABLED=0`)** thiết kế chuyên biệt để chạy nhận dạng văn bản từ **ảnh nhỏ, nhãn hàng, hóa đơn đơn giản, ảnh chụp đoạn chữ** trong hạn mức **Always Free (\$0/tháng vĩnh viễn)** của AWS.

---

## 1. Bí quyết giữ chi phí **\$0.00/tháng vĩnh viễn** trên AWS

Nhiều hướng dẫn thông thường dễ làm phát sinh chi phí ẩn sau 12 tháng đầu. Kiến trúc này loại bỏ toàn bộ các dịch vụ tính phí đó:

1. **Dùng `.zip` (`provided.al2023`) + Lambda Layer thay vì ECR Container Image**:
   - Amazon ECR chỉ miễn phí 500 MB trong 12 tháng đầu (sau đó tính phí lưu trữ mỗi tháng).
   - Triển khai bằng **`.zip` + Lambda Layer** được miễn phí **75 GB lưu trữ vĩnh viễn (Always Free)** và cold start nhanh hơn Container Image (`~40–80 ms` cho Go binary).
2. **Dùng Lambda Function URL thay vì API Gateway**:
   - API Gateway chỉ miễn phí 12 tháng đầu; **Lambda Function URL** cấp sẵn endpoint HTTPS miễn phí vĩnh viễn (bảo vệ bằng biến môi trường `OCR_API_KEY`).
3. **Nằm gọn trong hạn mức Always Free của AWS Lambda**:
   - AWS miễn phí vĩnh viễn **1.000.000 requests/tháng** và **400.000 GB-giây/tháng**.
   - Với cấu hình `1024 MB` RAM và ảnh nhỏ chạy mất `~80–150 ms`, bạn có thể xử lý **hàng triệu ảnh mỗi tháng với chi phí \$0**.
4. **3 tối ưu tốc độ tích hợp sẵn trong code**:
   - **Không ghi đĩa `/tmp`**: Ảnh được chuẩn hóa sang **8-bit Grayscale PNG** hoàn toàn trên RAM bằng Go thuần (tự phủ nền trắng cho PNG trong suốt, tự phóng 2x nếu ảnh chữ nhỏ dưới `64px` chiều cao) rồi truyền thẳng qua `stdin -> stdout` vào Tesseract.
   - **Tự động bật `OMP_THREAD_LIMIT=1`**: Ngăn OpenMP của Tesseract sinh 4 luồng gây nghẽn CPU trên môi trường <= 1 vCPU của Lambda (giúp chạy **nhanh hơn 3–4 lần**).
   - **Hỗ trợ gửi ảnh binary trực tiếp (`Content-Type: image/png`)**: Tiết kiệm 33% băng thông và thời gian giải mã so với bọc JSON Base64.
5. **CloudWatch Logs**: Đặt **Log retention = 3 days (hoặc 7 days)** cho Log Group `/aws/lambda/<ten-ham>` để luôn nằm dưới mức **5 GB miễn phí vĩnh viễn**.

---

## 2. Build gói `dist/function.zip` ngay trên Windows (không cần Docker)

Chạy script PowerShell có sẵn (tự biên dịch chéo sang Linux và gắn cờ thực thi Unix `0755` cho `bootstrap`):

```powershell
cd C:\Users\Administrator\.gemini\antigravity\scratch\ocr-lambda-go

# Build cho chip AWS Graviton2 (arm64 - khuyên dùng, rẻ & hiệu quả hơn 20%)
powershell -ExecutionPolicy Bypass -File .\scripts\build_windows.ps1 -Arch arm64

# Hoặc build cho x86_64 (amd64 - nếu dùng Lambda Layer x86_64 có sẵn)
powershell -ExecutionPolicy Bypass -File .\scripts\build_windows.ps1 -Arch amd64
```

Kết quả tạo ra file `dist/function.zip` chỉ nặng khoảng **~2.5 – 3.5 MB**!

---

## 3. Cài đặt trên AWS Lambda Console

1. **Tạo hàm Lambda**:
   - **Runtime**: `Amazon Linux 2023` (`provided.al2023`)
   - **Architecture**: `arm64` (hoặc `x86_64` khớp với Layer Tesseract bạn gắn)
   - **Memory**: `1024 MB` (hoặc `1769 MB` để nhận đủ 1 vCPU giúp OCR chạy cực nhanh), **Timeout**: `10 sec`
   - **Function URL**: Bật `Enable function URL` -> Auth type `NONE` (code Go đã tự kiểm tra khóa `OCR_API_KEY`).
2. **Upload code**: Tải file `dist/function.zip` lên hàm.
3. **Gắn Tesseract Lambda Layer**:
   - Gắn 1 Layer chứa `/opt/bin/tesseract`, `/opt/lib/` và `/opt/share/tessdata/eng.traineddata` (+ `vie.traineddata` nếu cần Tiếng Việt). Bạn có thể tạo Layer miễn phí ngay trên trình duyệt bằng **AWS CloudShell** với script `scripts/build_al2023_layer_cloudshell.sh`.
4. **Biến môi trường (Environment variables)**:
   - `OCR_API_KEY`: khóa bí mật (truyền qua `?key=...`, `?api_key=...` hoặc header `X-API-Key`; bắt buộc trên mọi endpoint trừ `/health` khi được đặt)
   - `TESSERACT_LANG`: mặc định `vie+eng` (tự động fallback về `eng` nếu thiếu `vie.traineddata`)
   - `TESSERACT_PSM`: mặc định `7` (1 dòng chữ; đặt `6` nếu ảnh có nhiều dòng)
   - `OCR_MODE`: mặc định `auto` (`auto` thử nhanh decoder ràng buộc thuần Go trước rồi mới gọi Tesseract thô nếu không khớp; `constrained` luôn ép định dạng 3 chữ số + từ chỉ số và fallback Tesseract whitelist/TSV; `raw` bỏ qua decoder ràng buộc)
   - `CAPTCHA_TTL_SECONDS`: thời gian giữ kết quả captcha theo `id` trước khi tự xóa (mặc định `600` = 10 phút)
   - `CAPTCHA_MAX_BODY_BYTES`: giới hạn body JSON cho `/captcha` (mặc định `2097152` = 2 MB)
   - `CAPTCHA_STORE_PATH`: đường dẫn file JSON lưu kết quả captcha qua các lần khởi động lại (tùy chọn; mặc định trống = chỉ lưu trên RAM để không ghi `/tmp` trên Lambda)

### Tự động Deploy bằng GitHub Actions (`.github/workflows/deploy-lambda.yml`)

Workflow tự động chạy `go test ./...`, biên dịch binary `bootstrap` (`CGO_ENABLED=0`, `provided.al2023`), đóng gói `dist/function.zip` và tự động tạo mới / cập nhật hàm Lambda + bật Function URL + đặt CloudWatch Logs retention `3 days` mỗi khi push lên nhánh `main` (hoặc bấm **Run workflow**).

Cài đặt trong **GitHub Repo → Settings → Secrets and variables → Actions**:
- **Secrets**:
  - `AWS_ACCESS_KEY_ID` và `AWS_SECRET_ACCESS_KEY` *(hoặc dùng OIDC với `AWS_ROLE_ARN`)*
  - `OCR_API_KEY`: khóa bí mật bảo vệ API trên Lambda
  - `LAMBDA_ROLE_ARN` *(tùy chọn — nếu tài khoản IAM không có quyền tự tạo Role và bạn chưa tạo sẵn hàm Lambda trên Console)*
- **Variables** *(tùy chọn, đã có mặc định)*:
  - `AWS_REGION`: mặc định `ap-southeast-1`
  - `LAMBDA_FUNCTION_NAME`: mặc định `ocr-captcha-api`
  - `LAMBDA_ARCH`: mặc định `arm64` (`arm64` hoặc `x86_64`)
  - `LAMBDA_MEMORY_MB`: mặc định `256`

---

## 4. API Captcha cho Game (100% tự động, không có Web UI / giải tay)

| Endpoint | Mục đích | Phản hồi chính |
|---|---|---|
| `POST /captcha?key=...` | Game gửi `{id, nick, prompt, image}` (PNG base64) | Luôn trả `200 {"answer":"9360"}` ngay lập tức: trả kết quả 4 chữ số nếu OCR giải được, hoặc trả **4 chữ số ngẫu nhiên (`0000`–`9999`)** nếu không giải được; idempotent theo `id` |
| `GET /captcha?key=...&id=...` | Game hỏi lại kết quả theo `id` | `200 {"answer":"..."}` (giữ nguyên 4 chữ số đã cấp), `404` nếu không tồn tại/hết hạn |

Tự kiểm tra local theo `API.md`:

```powershell
$env:ADDR = "127.0.0.1:8258"
$env:OCR_API_KEY = "abc123"
$env:CAPTCHA_STORE_PATH = "data/captchas.json"
go run ./cmd/ocr-lambda

# Terminal khác:
curl.exe -i -X POST "http://127.0.0.1:8258/captcha?key=abc123" -H "Content-Type: application/json" --data-binary "@test.json"
curl.exe -i "http://127.0.0.1:8258/captcha?key=abc123&id=test-1"
```

---

## 5. Định dạng ảnh mẫu hỗ trợ (Constrained OCR)

Pipeline hỗ trợ thêm bộ decoder ràng buộc từ vựng (`internal/ocr/constrained.go`, thuần Go, `CGO_ENABLED=0`) cho định dạng:

```regex
^[0-9]{3}\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$
```

- Kết hợp **template matching 1-bit** nhúng sẵn (`internal/ocr/templates.go`, ~5 KB, không kèm file font `.ttf`, không cần gọi Tesseract khi độ tin cậy cao → `< 5 ms/ảnh`) và **nhánh Tesseract whitelist + TSV confidence** (multi-pass + ánh xạ Levenshtein về 10 từ tiếng Việt) khi cần fallback.
- JSON response giữ nguyên toàn bộ trường cũ (`engine`, `image_format`, `image_width`, `image_height`, `processing_ms`, `line_count`, `full_text`, `lines`) và bổ sung các trường tùy chọn (`omitempty`): `digits`, `word`, `confidence`, `low_confidence`.

---

## 6. Gọi thử API

### Cách 1: Gửi trực tiếp file ảnh binary (Nhanh nhất & tiết kiệm băng thông nhất)

```powershell
curl.exe -X POST "https://<your-url>.lambda-url.<region>.on.aws/api/v1/ocr?mode=auto&lang=vie+eng&psm=7" `
  -H "X-API-Key: my-secret-key" `
  -H "Content-Type: image/png" `
  --data-binary "@sample.png"
```

### Cách 2: Gửi JSON Base64

```powershell
curl.exe -X POST "https://<your-url>.lambda-url.<region>.on.aws/api/v1/ocr" `
  -H "X-API-Key: my-secret-key" `
  -H "Content-Type: application/json" `
  -d "{\"image_base64\": \"iVBORw0KGgoAAAANSUhEUg...\", \"lang\": \"vie+eng\", \"psm\": 7, \"mode\": \"constrained\"}"
```

### Chạy thử ở máy Local & benchmark ảnh mẫu

Nếu máy local có cài Tesseract, bạn chạy trực tiếp cùng một mã nguồn ở chế độ HTTP server tại `http://127.0.0.1:8080`:

```powershell
go run ./cmd/ocr-lambda
```

Chạy benchmark trên 5 ảnh mẫu trong `example/`:

```powershell
go run ./cmd/ocr-bench
go run ./cmd/ocr-bench -mode constrained
go run ./cmd/ocr-bench -mode raw
go test ./internal/ocr -run '^TestExamples$' -v
powershell -ExecutionPolicy Bypass -File .\scripts\test_examples.ps1 -Mode bench -OcrMode constrained -Strict
```
