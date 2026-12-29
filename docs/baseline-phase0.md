# Baseline Giai đoạn 0 — Benchmark ảnh mẫu OCR

- **Ngày đo:** 2026-12-29
- **Môi trường:** Windows, Go 1.27.4, Tesseract CLI (`C:\Program Files\Tesseract-OCR\tesseract.exe`), `CGO_ENABLED=0`
- **Engine:** `tesseract-cli` (mặc định `TESSERACT_LANG=eng`, `TESSERACT_PSM=6`)
- **Pipeline đo:** `handler.Service.ServeHTTP` → decode PNG → `NormalizeToGrayPNG` → `ocr.Engine.Recognize` (đúng pipeline thật, không stub)

## Nhãn ground truth (người dùng đã xác nhận)

| Ảnh | Nhãn chuẩn hóa |
|---|---|
| `mau1.png` | `936 không` |
| `mau2.png` | `161 chín` |
| `mau3.png` | `706 năm` |
| `mau4.png` | `844 năm` |
| `mau5.png` | `279 chín` |

Ghi chú: người dùng xác nhận `mau4` có chữ là `năm` (không phải `tám` như ghi chú cũ trong `plan.md`); các nhãn còn lại giữ nguyên.

## Kết quả baseline (cấu hình mặc định `lang=eng`, `psm=6`)

Lệnh: `go run ./cmd/ocr-bench`

| File | Exact | Dist | CER | Latency (ms) | Expected | Got |
|---|---|---|---|---|---|---|
| `mau1.png` | no | 9 | 1.0000 | 240.13 | `936 không` | *(rỗng)* |
| `mau2.png` | no | 8 | 1.0000 | 278.65 | `161 chín` | *(rỗng)* |
| `mau3.png` | no | 7 | 1.0000 | 334.31 | `706 năm` | *(rỗng)* |
| `mau4.png` | no | 7 | 1.0000 | 237.66 | `844 năm` | *(rỗng)* |
| `mau5.png` | no | 8 | 1.0000 | 222.78 | `279 chín` | *(rỗng)* |

**Tổng kết baseline:**

- **Exact Match:** `0/5` (0.00%) — đúng như dự kiến trong `plan.md`
- **Avg Distance (Levenshtein):** `7.80`
- **Avg CER:** `1.0000`
- **Avg Latency:** `262.71 ms` (Max `334.31 ms`)

> Latency thay đổi nhẹ giữa các lần chạy (dao động ~210–335 ms/ảnh trên máy này). Kết quả `Exact`/`CER` ổn định.

## Ghi chú thêm

- Đã thử nhanh vài cấu hình khác cho mục đích tham khảo (`eng/psm=7`, `vie/psm=6`, `vie/psm=7`, `vie/psm=13`, `eng/psm=13`): vẫn **0/5 Exact**; phần lớn trả rỗng hoặc văn bản rác, CER trung bình ≥ 0.75.
- Test `TestExamples` trong `internal/ocr/examples_test.go` cho kết quả tương đương (`0/5`, Avg CER `1.0000`, Avg Latency ~`272 ms`).
- Chế độ server (`scripts/test_examples.ps1 -Mode server`) cho kết quả `Exact`/`CER` giống hệt; latency cao hơn (~`368 ms`) do cộng thêm HTTP overhead.

## Cách chạy lại

```powershell
# Benchmark đầy đủ (in bảng + tổng kết)
go run ./cmd/ocr-bench

# Chạy qua test
go test ./internal/ocr -run '^TestExamples$' -v

# Hoặc dùng script
powershell -ExecutionPolicy Bypass -File .\scripts\test_examples.ps1 -Mode bench
powershell -ExecutionPolicy Bypass -File .\scripts\test_examples.ps1 -Mode go-test
powershell -ExecutionPolicy Bypass -File .\scripts\test_examples.ps1 -Mode server -ServerUrl http://127.0.0.1:8080
```
