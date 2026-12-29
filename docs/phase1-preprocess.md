# Giai đoạn 1 — Nâng cấp tiền xử lý (`internal/ocr/preprocess.go`)

- **Ngày:** 2026-12-29
- **Trạng thái:** Hoàn thành — `go test ./...` và `go vet ./...` xanh (gồm toàn bộ test cũ trong `handler_test.go`).
- **Chữ ký giữ nguyên:** `NormalizeToGrayPNG(raw []byte, maxBytes int) ([]byte, PreprocessStats, error)` → output PNG Grayscale 8-bit.
- **Bổ sung:** `NormalizeToGrayPNGWithOptions(raw, maxBytes, PreprocessOptions)` + `DefaultPreprocessOptions()` để tinh chỉnh ngưỡng (dùng cho multi-pass ở GĐ2).

## Pipeline mới

1. **Composite trên nền trắng + ink mask nhị phân** từ luminance sau khi phủ nền (ngưỡng `InkThreshold = 128`, alpha ≥ 128 với ảnh đen trong suốt).
2. **Gán nhãn thành phần liên thông 8 hướng** (DFS trên `[]int32`, không thư viện ngoài):
   - Nét chữ chính: `diện tích ≥ 12 px` **và** `chiều cao ≥ 5 px` (nếu không có, nới lỏng bỏ điều kiện chiều cao; nếu vẫn không có → giữ toàn bộ mực, không xóa nhầm).
   - Dải chữ = bounding box các nét chính.
3. **Khử nhiễu hạt, giữ dấu tiếng Việt** — chỉ xét thành phần nhỏ `diện tích ≤ 6 px`:
   - **Giữ** nếu nằm trọn trong dải chữ **hoặc** cách nét chính ≤ `2 px` (khoảng cách Chebyshev, BFS nhiều nguồn).
   - **Loại** nếu xa chữ và ngoài dải chữ.
   - Thành phần `> 6 px` (ví dụ dấu trăng rời trên `ă`) luôn được giữ.
4. **Cắt sát bounding box nội dung còn lại** → phóng hệ số nguyên `scale = ceil(64 / contentH)` (tối đa 8; giới hạn tổng kích thước ≤ 6000 px) bằng `x/image/draw` Nearest → nhị phân hóa lại 0/255.
5. **Bù lề trắng 20 px mỗi phía**; nếu chiều cao output vẫn < 64 px (ảnh chỉ có nét ngang 1 px) thì bù thêm lề cho đủ 64 px. Ảnh trống hoàn toàn → nền trắng đã phóng (500×75 với ảnh 100×15).

`PreprocessStats` giữ các trường cũ (`OriginalWidth/Height`, `ProcessedWidth/Height`, `Format`) và bổ sung: `Scale`, `Components`, `MainComponents`, `KeptComponents`, `RemovedNoiseComponents`, `RemovedNoisePixels`, `ContentWidth`, `ContentHeight`.

## Kết quả trên 5 ảnh mẫu `example/`

| Ảnh | Thành phần | Chính | Giữ | Loại (comp / px) | Nội dung crop | Scale | Output |
|---|---|---|---|---|---|---|---|
| `mau1.png` | 36 | 4 | 23 | 13 / 19 | 71×15 | 5 | 395×115 |
| `mau2.png` | 50 | 3 | 19 | 31 / 49 | 56×15 | 5 | 320×115 |
| `mau3.png` | 47 | 1 | 20 | 27 / 38 | 53×15 | 5 | 305×115 |
| `mau4.png` | 48 | 2 | 17 | 31 / 44 | 59×15 | 5 | 335×115 |
| `mau5.png` | 54 | 3 | 24 | 30 / 48 | 58×15 | 5 | 330×115 |

- Output là PNG xám 8-bit chỉ gồm 2 giá trị 0/255, lề trắng 20 px sạch, chữ cao 75 px.
- Bất biến được test kiểm chứng: `số pixel đen output = (tổng pixel mực gốc − RemovedNoisePixels) × Scale²` → không mất nét chữ/dấu nào; dấu `ă` rời của `mau4` (11 px, 9×2) được giữ.
- Nhiễu hạt nằm sát nét chữ (≤ 2 px) vẫn còn lại theo đúng thiết kế (không thể phân biệt với dấu chỉ bằng hình học); GĐ2 sẽ xử lý bằng decoder ràng buộc từ vựng.

## Benchmark sau GĐ1 (chưa có decoder ràng buộc)

`go run ./cmd/ocr-bench` (`eng`, `psm=6`): vẫn **0/5 Exact**, Avg CER 1.0000, Avg Latency ~275 ms (`mau5` bắt đầu đọc ra chuỗi rác `zethiey` thay vì rỗng). Đúng kỳ vọng: GĐ1 chỉ làm sạch/phóng ảnh, độ chính xác sẽ đến từ GĐ2 (`constrained.go`).

## Kiểm thử

`internal/ocr/preprocess_test.go`:

- Ảnh tổng hợp 100×15 trong suốt + chữ + dấu sát chữ + nhiễu xa → loại đúng 3 cụm/8 px nhiễu, giữ dấu, bbox 13×10, scale 7, output 131×110 nhị phân, dấu được giữ đúng vị trí.
- Nền trắng đục, alpha bán trong suốt (200 → mực; 100 → nền), xám nhạt không phải mực.
- Ảnh trống, ảnh vệt ngang 1 px (120×40, 100×36) vẫn cho chiều cao ≥ 64 px.
- Tinh chỉnh `PreprocessOptions` (`DiacriticMaxDistance`, `TargetContentHeight`, `PadPx`).
- Lỗi rỗng / không phải ảnh / vượt `maxBytes`.
- 5 ảnh mẫu thật trong `example/`: thống kê, kích thước, tính nhị phân, lề trắng, bất biến bảo toàn mực.

Chạy nhanh:

```powershell
go test ./internal/ocr -run 'TestNormalizeToGrayPNG' -v
go test ./...
go vet ./...
```
