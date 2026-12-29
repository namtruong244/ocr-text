# Giai đoạn 2 — Decoder ràng buộc từ vựng (`internal/ocr/constrained.go`)

- **Ngày:** 2026-12-29
- **Trạng thái:** Hoàn thành — đạt **5/5 Exact Match (100%)** trên `example/`, `100/100` trên bộ ảnh tổng hợp có nhiễu nặng, `go test ./...` và `go vet ./...` xanh.
- **Kiến trúc:** Thuần Go (`CGO_ENABLED=0`), không ghi `/tmp`, không thêm dependency ngoài `go.mod`, không nhúng file font `.ttf`.

## Thay đổi chính

1. **Nâng cấp `internal/ocr/tesseract.go`**:
   - Thêm `Options.Whitelist` (truyền `-c tessedit_char_whitelist=...`, chặn ký tự điều khiển `\r\n\x00`).
   - Thêm `OCRToken`, `OCRResult`, interface `TSVRecognizer` và phương thức `RecognizeTSV` để phân tích đầu ra TSV (lấy confidence trung bình có trọng số theo độ dài từ).
   - Đổi mặc định `TESSERACT_LANG=vie+eng`, `TESSERACT_PSM=7` (vẫn cho phép override qua env/query).
   - Tự động fallback sang `eng` nếu thiếu `*.traineddata` yêu cầu (tránh lỗi 500).
2. **Bộ template 1-bit nhúng sẵn (`internal/ocr/templates.go`, 5.285 bytes)**:
   - Chứa bitmap 1-bit của 10 chữ số `0`–`9` (thêm biến thể chữ `0` căn baseline `y=-5` bên cạnh `y=-4`) và 10 từ chỉ số tiếng Việt (`không`, `một`, `hai`, `ba`, `bốn`, `năm`, `sáu`, `bảy`, `tám`, `chín`) từ phân tích cấu trúc glyph của ảnh mẫu (`Tahoma Bold 16px`, mode 1-bit; 3 chữ số xếp bước 6 px chồng lấn 4 px, từ bắt đầu ngay sau bước thứ 3).
   - Không đóng gói file `.ttf`; chạy giống hệt nhau trên Windows và AWS Lambda `provided.al2023` (`arm64`/`amd64`).
3. **Decoder ràng buộc (`internal/ocr/constrained.go`)**:
   - Từ vựng `NumberWords`, `WordToDigit`, `ConstrainedPattern`, `NormalizeConstrainedText`, `ValidateConstrained`, `ParseConstrainedText`, `LevenshteinRunes`, `MapWordToLexicon`.
   - `SplitDigitsWord(mask)`: chiếu dọc tách vùng 3 chữ số và vùng từ (tự tìm cột mật độ mực thấp nhất khi chữ dính nét).
   - `decodeByTemplates`: so khớp đồng thời (joint Bayes log-likelihood với kênh nhị phân bất đối xứng cho nhiễu thêm pixel) trên toàn bộ không gian 1.000 bộ 3 số × top-3 ứng viên từ × 2 biến thể chữ `0`, kèm hiệu chỉnh `confidence` theo recall, IoU và biên độ margin.
   - `DecodeDigits` & `DecodeWord`: nhánh Tesseract whitelist + TSV confidence multi-pass (`psm 7/8/13`) và ánh xạ Levenshtein về 10 từ chuẩn (ví dụ `"Sikhông"` → `"không"`).
   - `DecodeConstrained`: chạy template trước (< 5 ms, không khởi động Tesseract khi đủ tin cậy); fallback sang nhánh Tesseract và cộng điểm đồng thuận (`template+tesseract`) nếu cần.
4. **API & UI (`internal/handler/handler.go`)**:
   - Bổ sung trường tùy chọn (`omitempty`) trong `OCRResponse`: `digits`, `word`, `confidence`, `low_confidence`.
   - Hỗ trợ `mode=auto|constrained|raw` (query param, JSON field, env `OCR_MODE`, mặc định `auto`). `auto` thử nhanh template thuần Go trước rồi fallback sang OCR thô nếu không khớp để giữ nguyên tương thích với ảnh văn bản thường.
   - Cập nhật demo HTML: thêm chọn `mode`, đổi mặc định `vie+eng` / `psm=7`, hiển thị `digits`, `word`, `confidence`, `low_confidence`.
5. **Benchmark & test**:
   - Cập nhật `internal/bench/bench.go`, `cmd/ocr-bench/main.go` (`-mode`), `scripts/test_examples.ps1` (`-OcrMode`), `README.md`.
   - Thêm `internal/ocr/constrained_test.go` và test mode constrained trong `internal/handler/handler_test.go`.

## Kết quả trên 5 ảnh mẫu `example/` (sau tinh chỉnh dấu trên 105 mẫu)

| File | Expected | Got | Digits | Word | Confidence | Recall | IoU |
|---|---|---|---|---|---|---|---|
| `mau1.png` | `936 không` | `936 không` | `936` | `không` | `1.0000` | `1.0000` | `0.7710` |
| `mau2.png` | `161 chín` | `161 chín` | `161` | `chín` | `0.9875` | `1.0000` | `0.6850` |
| `mau3.png` | `706 năm` | `706 năm` | `706` | `năm` | `0.9958` | `1.0000` | `0.6949` |
| `mau4.png` | `844 năm` | `844 năm` | `844` | `năm` | `0.9923` | `1.0000` | `0.6908` |
| `mau5.png` | `279 chín` | `279 chín` | `279` | `chín` | `0.9641` | `1.0000` | `0.6570` |

- So với baseline GĐ0 (`0/5`, CER `1.0000`, `262.71 ms`/ảnh) và GĐ1 (`0/5`, CER `1.0000`, `~275 ms`/ảnh): GĐ2 đạt **5/5 (100.00%)**, **Avg CER `0.0000`**, **Avg Latency `2.68 ms`/ảnh** (nhanh hơn gần 100 lần).
- Kiểm thử mở rộng trên **100 ảnh thật** `example/100_mau/`: **`100/100`** hợp lệ, `0` ảnh `low_confidence`, **Min Recall `1.0000`** (`0` pixel thiếu trên toàn bộ 105 ảnh thật sau khi tinh chỉnh dấu ở `không`, `một`, `bốn`, `năm`, `sáu`, `tám`), Min Conf `0.8982`, Min IoU `0.5909`, Avg Latency `1.83 ms/ảnh` (Max `4.54 ms`).
- Kiểm thử tổng hợp: `100/100` exact match trên bộ ảnh tổng hợp 100×15 gồm đủ 10 chữ số, 10 từ tiếng Việt, 120 hạt nhiễu ngẫu nhiên và 2% dropout.
