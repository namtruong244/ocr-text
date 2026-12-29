# Kế hoạch: Dùng source code hiện tại OCR ảnh mẫu trong `example/`

> Tài liệu lập ngày 29/12/2026. Trạng thái: **Kế hoạch (chưa sửa mã nguồn)**.
> Phạm vi: giữ nguyên kiến trúc Go (`CGO_ENABLED=0`, thuần Go, không ghi `/tmp`, chạy local + AWS Lambda Function URL, chi phí $0).

---

## 1. Bối cảnh & mục tiêu

### 1.1. Mục tiêu
- Dùng chính mã nguồn hiện tại (`ocr-lambda-go`) để OCR đúng **5 ảnh mẫu** trong `example/` (`mau1.png` … `mau5.png`).
- Giữ nguyên API `POST /api/v1/ocr`, `GET /health`, `GET /` (demo HTML), cơ chế `X-API-Key`, giới hạn dung lượng, timeout và khả năng chạy trên AWS Lambda Function URL với chi phí **$0/tháng**.

### 1.2. Ràng buộc nghiệp vụ đã biết (quan trọng)
- Ảnh OCR **chỉ có 1 dạng duy nhất** như 5 ảnh mẫu.
- Nội dung ảnh **bắt đầu bằng 3 chữ số** và **kết thúc bằng 1 chữ số ở dạng chữ tiếng Việt**.
- Không gian kết quả chỉ còn **1.000 × 10 = 10.000 chuỗi** → bài toán là **OCR có ràng buộc từ vựng (constrained decoding)** chứ không phải OCR văn bản tổng quát.

**Từ vựng cố định (lexicon):**

| Giá trị | Từ tiếng Việt |
|---|---|
| 0 | `không` |
| 1 | `một` |
| 2 | `hai` |
| 3 | `ba` |
| 4 | `bốn` |
| 5 | `năm` |
| 6 | `sáu` |
| 7 | `bảy` |
| 8 | `tám` |
| 9 | `chín` |

**Regex kiểm tra kết quả:**

```regex
^[0-9]{3}\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$
```

> ⚠️ Cần người dùng **xác nhận nhãn đúng (ground truth)** của 5 ảnh mẫu, đặc biệt là 3 chữ số đầu. Dấu hiệu ban đầu khi phân tích:
> - `mau1` kết thúc bằng `không` -> 9360
> - `mau2` có vẻ kết thúc bằng `chín` -> 1619
> - `mau3` có vẻ kết thúc bằng `năm` -> 7065
> - `mau4` có vẻ kết thúc bằng `tám` -> 8445
> - `mau5` chưa xác định chắc chắn -> 2799
>
> Ngoài ra cần xác nhận generator có dùng biến thể `lăm`/`tư` không (chuẩn tiếng Việt đứng một mình là `năm`/`bốn`). Nếu có, bổ sung vào lexicon.

---

## 2. Khảo sát hiện trạng (đã chạy thực tế)

### 2.1. Đặc điểm ảnh mẫu

| File | Kích thước | Định dạng | Nội dung quan sát được |
|---|---|---|---|
| `example/mau1.png` … `mau5.png` | 100 × 15 px | PNG RGBA (color type 6), interlaced = 0 | Nền **trong suốt** (alpha 0), chữ màu đen đục (alpha 255); chiều cao chữ ~12–15 px; có **dấu tiếng Việt**; ký tự dính nét; **nhiều hạt nhiễu đen** (đốm 1–3 px) rải rác cả trong lẫn ngoài chữ. Trông như ảnh CAPTCHA. |
| Màu sắc | — | — | Chỉ có 2 giá trị pixel: `(0,0,0,0)` và `(0,0,0,255)` (nhị phân, không có anti-alias). |

Phân bố thành phần liên thông (8 hướng) trên ảnh gốc: mỗi ảnh có **36–54 thành phần**, trong đó chỉ **3–4 thành phần lớn** là nét chữ (kích thước 46–294 px), còn lại là nhiễu hạt (1–6 px). Một số dấu tiếng Việt cũng là thành phần nhỏ nằm sát nét chữ → **khử nhiễu phải phân biệt nhiễu xa chữ với dấu gần chữ**.

### 2.2. Baseline với pipeline hiện tại

Chạy `go run ./cmd/ocr-lambda` (hoặc bản build local) và gửi từng ảnh dạng binary `Content-Type: image/png`:

| Cấu hình | mau1 | mau2 | mau3 | mau4 | mau5 |
|---|---|---|---|---|---|
| `lang=eng, psm=6` (mặc định code + README) | rỗng | rỗng | rỗng | rỗng | rỗng |
| `lang=eng, psm=7` | rỗng | rỗng | rỗng | rỗng | rỗng |
| `lang=vie, psm=6` | rỗng | rỗng | rỗng | rỗng | rỗng |
| `lang=vie, psm=7` | rỗng | rỗng | rỗng | rỗng | rỗng |
| `lang=vie, psm=13` | `x©†IRIIOBRBMTD ˆ` | `“KWñNlncc ˆ` | `H3 1S ˆ` | `T32 2:50 DU` | `TS [AÚY CC ˆ` |
| `lang=eng, psm=13` | `SSHKNGHE:` | `“BERS` | `TARAS` | `OAT` | `AREER` |

→ **Kết quả đúng: 0/5 ảnh.** Thời gian xử lý ~160–200 ms/ảnh (chủ yếu là khởi động tiến trình Tesseract).

### 2.3. Thử nghiệm ngoài pipeline (để định hướng giải pháp)

Đã thử ngoài mã nguồn (chỉ để đánh giá, không đưa vào code):

1. **Khử nhiễu thành phần nhỏ + phóng to Lanczos/Nearest/Bicubic 2x–8x + nhị phân hóa** rồi chạy Tesseract:
   - `-l vie --psm 7/8/13`, `tessdata_fast` và `tessdata_best`, whitelist ký tự tiếng Việt:
   - Kết quả tốt nhất chỉ ra **mảnh từ**: `"không"`, `"Sikhông"`, `"khin"`, `"THẬN"`, `"tham"`, `"năm"`, `"tuft"`… → **không bao giờ ra đủ chuỗi 3 số + từ**.
2. **Giới hạn whitelist chỉ chữ số (`0123456789`)** trên toàn ảnh hoặc crop phần số bên trái (Tesseract psm 6/7/8/13): hầu hết rỗng; chỉ nhận lẻ tẻ `"13"`, `"7"`, `"2"`, `"32"`, `"532"` → không đủ 3 chữ số.
3. **RapidOCR (ONNX)** và **VietOCR (vgg_transformer)** tham khảo thêm: cũng chỉ ra chuỗi rác (`"bkhin"`, `"8Hhatm"`, `"Zqthtr"`…); riêng VietOCR đọc thô `mau1` ra `"số không"` (gợi ý đúng phần từ cuối, nhưng phần số vẫn sai).

### 2.4. Nguyên nhân gốc (root cause)

1. **Tiền xử lý chưa đủ** (`internal/ocr/preprocess.go` – `NormalizeToGrayPNG`):
   - Chỉ phủ nền trắng → xám → nếu `h < 64` thì phóng **2x CatmullRom một lần duy nhất** (15 px → 30 px, vẫn dưới ngưỡng 64 px mà chính test `handler_test.go` kỳ vọng).
   - **Không khử nhiễu hạt** (nhiễu chiếm phần lớn số thành phần liên thông).
   - **Không cắt sát chữ / bù lề trắng**.
   - **Không nhị phân hóa**; nội suy CatmullRom làm nhòe nét chữ nhị phân.
2. **Cấu hình Tesseract sai với dữ liệu** (`internal/ocr/tesseract.go`):
   - Mặc định `TESSERACT_LANG=eng`, `TESSERACT_PSM=6` → ảnh là tiếng Việt một dòng, nên sai cả ngôn ngữ lẫn kiểu phân trang.
   - Chỉ đọc `stdout` dạng text, không dùng confidence (TSV) để chọn kết quả giữa nhiều lần chạy/biến thể.
3. **Không có ràng buộc từ vựng/định dạng**: Tesseract được tự do sinh ký tự rác thay vì bị ép vào `[0-9]{3}` + 1 trong 10 từ chỉ số.
4. **Model Tesseract** trong layer đang dùng `tessdata_fast` (kém chính xác hơn `tessdata_best` cho ảnh nhỏ/dấu tiếng Việt).

**Kết luận:** Chỉ tinh chỉnh tham số Tesseract **không đủ** để đạt 5/5. Cần: **tiền xử lý phù hợp + cấu hình đúng + decoder ràng buộc từ vựng** (tận dụng đặc tả "3 chữ số + 1 từ chỉ số"), và nếu cần thì bổ sung bộ phân loại/template hoặc fine-tune.

---

## 3. Kiến trúc đề xuất

```
Ảnh 100×15 RGBA (hoặc ảnh cùng dạng)
  │
  ▼
[1] Tiền xử lý  ── internal/ocr/preprocess.go
    • Phủ nền trắng, tách ink mask nhị phân
    • Khử nhiễu hạt (giữ dấu tiếng Việt)
    • Cắt bounding box nội dung + bù lề trắng
    • Phóng to tới chiều cao ≥ 64–80 px, nhị phân hóa giữ nét sắc
  │
  ▼
[2] Tách vùng  ── internal/ocr/constrained.go
    • Vùng SỐ (bên trái, 3 ký tự) | Vùng TỪ (bên phải)
  │
  ├──► [3A] Nhận dạng 3 chữ số
  │         • Tesseract whitelist 0-9 (psm 7/8/10) + TSV confidence, multi-pass
  │         • và/hoặc template matching / kNN 10 chữ số (thuần Go)
  │         • Ràng buộc: đúng 3 chữ số
  │
  └──► [3B] Nhận dạng từ chỉ số (10 ứng viên)
            • Chấm điểm template bitmap cho 10 từ (không, một, hai, ba, bốn, năm, sáu, bảy, tám, chín)
            • Kết hợp Tesseract -l vie + whitelist ký tự → map về ứng viên gần nhất (Levenshtein)
            • Chọn ứng viên điểm cao nhất
  │
  ▼
[4] Ghép & kiểm tra
    • Validate regex ^[0-9]{3}\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$
    • Nếu confidence thấp → thử lại biến thể tiền xử lý khác, hoặc đánh dấu low_confidence
  │
  ▼
JSON response (tương thích ngược):
  full_text = "<digits> <word>"
  lines     = ["<digits> <word>"]  (hoặc tách theo dòng như cũ)
  digits    = "123"          (trường mới, omitempty)
  word      = "không"        (trường mới, omitempty)
  confidence= 0.97           (trường mới, omitempty)
  ... các trường cũ giữ nguyên (engine, image_format, image_width, ...)
```

Nguyên tắc thiết kế:
- **Thuần Go**, dùng `image`, `golang.org/x/image/draw` — giữ `CGO_ENABLED=0`.
- **Không ghi `/tmp`**: mọi xử lý trên RAM, ảnh truyền qua `stdin → stdout` cho Tesseract như hiện tại.
- Mọi thứ nằm sau interface `ocr.Engine` / trong `internal/ocr` để không phá vỡ `handler.go`.

---

## 4. Kế hoạch theo giai đoạn

### Giai đoạn 0 — Chốt nhãn & dựng benchmark (≈0.5 ngày)

**Việc cần làm**
1. Tạo `example/labels.json` chứa nhãn đúng của 5 ảnh mẫu (người dùng xác nhận):
   ```json
   {
     "mau1.png": "936 không",
     "mau2.png": "161 chín",
     "mau3.png": "706 năm",
     "mau4.png": "844 năm",
     "mau5.png": "279 chín"
   }
   ```
   (Đã xác nhận; thống nhất định dạng chuẩn hóa: lowercase, trim, gộp khoảng trắng.)
2. Viết bộ benchmark chạy **đúng pipeline thật** trên toàn bộ `example/*.png`:
   - `internal/ocr/examples_test.go` (hoặc `cmd/ocr-bench/main.go`).
   - Với mỗi ảnh: đọc file → chạy `NormalizeToGrayPNG` + `engine.Recognize` (hoặc gọi qua `handler.Service.ServeHTTP` với `httptest`) → in text nhận được, Exact Match (sau chuẩn hóa), khoảng cách Levenshtein/CER, thời gian (ms).
   - Tổng kết: `Exact: x/5`, `Avg CER`, `Avg latency`.
3. Thêm script tiện dụng `scripts/test_examples.ps1` (gọi server local hoặc chạy `go test -run TestExamples -v`).
4. Ghi baseline hiện tại (**0/5**) để so sánh sau từng bước — xem `docs/baseline-phase0.md`.

**Deliverables:** `example/labels.json`, benchmark test, script chạy, báo cáo baseline.

---

### Giai đoạn 1 — Nâng cấp tiền xử lý (`internal/ocr/preprocess.go`) (≈1 ngày)

Mục tiêu: biến ảnh 100×15 nhiễu thành ảnh sạch, đủ lớn, nét sắc để bước nhận dạng dễ hơn.

**Thay đổi cụ thể trong `NormalizeToGrayPNG` (giữ nguyên chữ ký hàm và output: grayscale 8-bit PNG):**
1. **Composite trên nền trắng + tách ink mask nhị phân** (ngưỡng alpha/luminance, mặc định ~128; tham số hóa).
2. **Khử nhiễu hạt bằng thành phần liên thông 8 hướng** (BFS/DFS trên mảng `[]bool`, không cần thư viện ngoài):
   - Xác định bounding box chính của chữ (các thành phần lớn: diện tích ≥ ngưỡng, chiều cao ≥ ~5 px).
   - **Loại bỏ** thành phần nhỏ (diện tích ≤ ~4–6 px) **nằm cách xa nét chữ chính** (khoảng cách > 2–3 px).
   - **Giữ lại** thành phần nhỏ nằm sát/trong dải chữ vì đó là **dấu tiếng Việt** (sắc, huyền, hỏi, ngã, nặng, chấm `i`).
   - Có thể kết hợp thêm median 3×3 hoặc morphological opening nếu còn nhiễu dính nét; đưa các ngưỡng thành hằng số/tham số dễ tinh chỉnh.
3. **Cắt sát bounding box nội dung + bù lề trắng** (~16–32 px mỗi phía) — Tesseract nhận dạng tốt hơn nhiều khi có lề.
4. **Phóng ảnh tới chiều cao đích ≥ 64–80 px** (ảnh 15 px → 5x = 75 px; dùng vòng lặp hệ số nguyên hoặc tính scale = ceil(targetH / h)):
   - Dùng `x/image/draw` với Lanczos/Nearest; sau khi phóng, **nhị phân hóa lại** (ngưỡng) để giữ nét sắc thay vì xám nhòe.
   - Sửa lỗ hổng logic hiện tại: code cũ chỉ `if h < 64 { 2x }` → ảnh 15 px chỉ lên 30 px, không đạt ngưỡng 64 px mà test `handler_test.go` đang kiểm tra.
5. Cập nhật `PreprocessStats` (giữ các trường cũ; có thể bổ sung `KeptComponents`, `RemovedNoisePixels` nếu tiện debug).

**Kiểm thử:**
- Unit test mới trong `internal/ocr/preprocess_test.go`:
  - Ảnh 100×15 trong suốt + chữ đen + chèn đốm nhiễu → sau tiền xử lý: nhiễu xa chữ bị loại, dấu sát chữ được giữ; chiều cao đầu ra ≥ 64 px; output là PNG grayscale 8-bit hợp lệ.
  - Ảnh 120×40 hiện có trong test handler vẫn tăng lên ≥ 64 px.
  - Các test hiện tại trong `handler_test.go` vẫn xanh.

**Deliverables:** `preprocess.go` cập nhật + `preprocess_test.go`.

---

### Giai đoạn 2 — Decoder ràng buộc từ vựng (`internal/ocr/constrained.go`) (≈1–2 ngày)

Mục tiêu: ép kết quả vào đúng định dạng `3 chữ số + 1 từ chỉ số`, không phụ thuộc hoàn toàn vào khả năng "đọc thông" của Tesseract.

**Thành phần mới trong `internal/ocr/constrained.go`:**
1. **Bảng từ vựng** `NumberWords` (10 từ) + map `word → digit`, hàm `Normalize(text)`, `Validate(digits, word)`.
2. **Tách vùng** `SplitDigitsWord(mask)`:
   - Chiếu dọc mask đã khử nhiễu để tìm khoảng trắng ngăn cách cụm số (trái) và cụm từ (phải).
   - Nếu chữ dính nhau: ước lượng theo bề rộng ký tự trung bình để tách sau chữ số thứ 3, hoặc chọn khoảng trống có tổng ink thấp nhất trong vùng giữa.
   - Trả 2 mask/crop + tọa độ cắt (để debug).
3. **Nhận dạng vùng số** (`DecodeDigits`):
   - **Nhánh Tesseract**: gọi engine với `-l eng --psm 7/8/10 -c tessedit_char_whitelist=0123456789` (thêm tuỳ chọn `Whitelist` vào `ocr.Options`), đọc kết quả dạng **TSV** để lấy confidence trung bình; chỉ chấp nhận chuỗi khớp `^[0-9]{3}$`.
   - **Nhánh template/kNN thuần Go**: render sẵn 10 template chữ số `0–9` (từ font tương tự hệ thống hoặc font đi kèm trong `internal/ocr/templates/`); chuẩn hóa từng ký tự về khung cố định (ví dụ 12×16, có thể phóng 2x trước khi chuẩn hóa); tính điểm tương đồng (IoU/correlation sau khi căn chỉnh ±1–2 px) → chọn argmax cho từng chữ số. Dùng để dự phòng hoặc cộng điểm với nhánh Tesseract.
   - **Multi-pass**: chạy 2–3 biến thể tiền xử lý (ví dụ khử nhiễu bật/tắt, scale 4x/6x, psm 7/8) → chọn ứng viên có tổng confidence cao nhất.
4. **Nhận dạng vùng từ** (`DecodeWord`):
   - **Template matching 10 từ**: render 10 từ bằng font tương tự (Times/Arial/Segoe UI… tùy kết quả so khớp thực nghiệm, hoặc font gốc nếu người dùng cung cấp), fit về cùng khung với vùng từ, tính điểm tương đồng bitmap → chọn argmax.
   - **Tesseract hỗ trợ**: `-l vie --psm 7/8` + whitelist các ký tự có trong 10 từ; map chuỗi đọc được về ứng viên gần nhất bằng Levenshtein (chuẩn hóa theo độ dài) + cộng điểm với template.
   - Loại bỏ hoàn toàn các kết quả ngoài 10 từ (ví dụ `"THẬN"`, `"tham"`, `"Sikhông"`).
5. **Ghép kết quả** (`DecodeConstrained`): trả `digits`, `word`, `fullText = digits + " " + word`, `confidence`; nếu confidence < ngưỡng → thử biến thể tiền xử lý khác; nếu vẫn thấp → đánh dấu `low_confidence`.

**Thay đổi liên quan:**
- `internal/ocr/tesseract.go`:
  - Thêm trường `Whitelist string` vào `ocr.Options` (và tham số tương ứng cho `Recognize` nếu cần), thêm hàm/hành vi đọc **TSV** (`tesseract stdin stdout ... tsv` hoặc dùng `tsv` thay text) để lấy confidence từng từ/ký tự.
  - Đổi mặc định: `TESSERACT_LANG` = `vie+eng` (hoặc `vie`), `TESSERACT_PSM` = `7`; vẫn cho override qua env/query như hiện tại.
  - Tùy chọn fallback: nếu `lang` yêu cầu không có trong tessdata → quay về `eng` để không lỗi 500.
- `internal/handler/handler.go`:
  - Thêm các trường `Digits`, `Word`, `Confidence` (`omitempty`) vào `OCRResponse`; giữ nguyên `Engine`, `ImageFormat`, `ImageWidth`, `ImageHeight`, `ProcessingMs`, `LineCount`, `FullText`, `Lines`.
  - Thêm chế độ nhận dạng ràng buộc: có thể bật mặc định cho ảnh dạng này (hoặc tham số query `mode=constrained|auto`, mặc định `auto`: thử constrained trước, nếu không khớp regex thì trả kết quả Tesseract thô như cũ để không phá vỡ các trường hợp ảnh khác).
- `internal/handler/handler_test.go`: thêm test cho `OCRResponse` mới, test mode constrained với engine stub, giữ nguyên các test cũ.
- Demo HTML trong `handler.go`: hiển thị thêm `digits`, `word`, `confidence`.
- `README.md`: cập nhật mô tả định dạng hỗ trợ, env mặc định mới, ví dụ gọi API.

**Kiểm thử & nghiệm thu GĐ 2:**
- Chạy benchmark GĐ 0 trên 5 ảnh mẫu → mục tiêu **5/5 Exact Match**.
- `go test ./...` xanh.
- Thời gian xử lý mục tiêu < 1–2 s/ảnh local (multi-pass Tesseract vẫn nhỏ vì ảnh rất nhỏ).

**Deliverables:** `internal/ocr/constrained.go`, cập nhật `tesseract.go`, `handler.go`, test, README, kết quả benchmark.

---

### Giai đoạn 3 — Decision gate: nếu GĐ 2 chưa đạt 5/5 (≈2–4 ngày)

Chỉ thực hiện nếu sau GĐ 2 chưa đạt tiêu chí (ví dụ < 5/5 trên `example/`, hoặc CER trung bình > 5%). Chọn 1 hoặc kết hợp các hướng sau — **tất cả giữ nguyên API, chỉ thay/bổ sung phía sau `ocr.Engine` hoặc bộ template**:

**Hướng A — Tăng cường template/kNN (ưu tiên, thuần Go, rẻ nhất):**
- Xin người dùng **generator gốc** hoặc **font gốc** đã tạo ảnh.
- Sinh dữ liệu tổng hợp cùng style: ảnh 100×15 RGBA nền trong suốt, chữ đen nhị phân, font nhỏ 12–15 px, dấu tiếng Việt, ký tự sát nhau, biến dạng nhẹ (dịch/wave), nhiễu hạt; gán nhãn tự động.
- Từ dữ liệu tổng hợp, trích đặc trưng từng ký tự số và từng từ → lưu bộ template/kNN (hoặc trọng số nhỏ gọn) nhúng vào binary Go (hoặc file trong layer).
- Với 10 lớp chữ số + 10 lớp từ, kNN/template thường đạt độ chính xác rất cao trên ảnh cùng nguồn.

**Hướng B — Fine-tune Tesseract LSTM (`tesstrain`):**
- Sinh dữ liệu tổng hợp dạng dòng `\d{3} <từ>` cùng style ảnh mẫu + vài ảnh thật (nếu có).
- Huấn luyện `vie_captcha.traineddata` (vài MB) từ base `vie` (tessdata_best) hoặc từ đầu với bộ ký tự tiếng Việt + chữ số.
- Bỏ file vào layer (`/opt/share/tessdata/`), đặt `TESSERACT_LANG=vie_captcha` (hoặc tên tương ứng) — pipeline hiện tại dùng ngay được.
- Lưu ý: cần môi trường Linux/WSL/Docker để chạy `tesstrain` (không chạy native Windows), nhưng file `.traineddata` thành phẩm chỉ là dữ liệu.

**Hướng C — Model nhỏ (CNN/CRNN) export ONNX:**
- Chỉ cân nhắc nếu Hướng A/B không đủ và cần tổng quát hóa cho biến dạng lớn: train model nhỏ (input 15×100 hoặc 30×200) dự đoán chuỗi `digits` + `word`, export ONNX; thêm ONNX Runtime vào Lambda layer (vẫn `$0`, vẫn trong giới hạn layer) và một implementation `ocr.Engine` mới gọi model qua layer.

**Bổ sung dữ liệu đánh giá:**
- Yêu cầu người dùng cung cấp thêm **20–100 ảnh cùng nguồn kèm nhãn** (hoặc chạy generator để sinh) → chia train/held-out; tiêu chí ≥ 95% exact-match trên held-out, tránh overfit 5 ảnh.

---

### Giai đoạn 4 — Đóng gói, kiểm thử & triển khai (≈0.5 ngày)

1. Chạy toàn bộ kiểm thử:
   ```powershell
   go test ./...
   go vet ./...
   ```
2. Build lại gói Lambda (bản `arm64` hoặc `amd64` khớp layer):
   ```powershell
   powershell -ExecutionPolicy Bypass -File .\scripts\build_windows.ps1 -Arch arm64
   ```
   (hoặc `-Arch amd64`).
3. Cập nhật `scripts/build_al2023_layer_cloudshell.sh`:
   - Tải `vie.traineddata` + `eng.traineddata` từ **`tessdata_best`** thay vì `tessdata_fast` (tổng ~28 MB, vẫn dưới hạn mức layer 50 MB zip / 250 MB giải nén, vẫn $0).
   - Nếu có model tự train (GĐ 3): copy thêm vào `/opt/share/tessdata/`.
4. Biến môi trường Lambda khuyến nghị:
   - `TESSERACT_LANG=vie+eng`
   - `TESSERACT_PSM=7`
   - (giữ `OCR_API_KEY`, `OCR_MAX_IMAGE_BYTES`, `OCR_TIMEOUT_SECONDS` như cũ)
5. Smoke test:
   - Local: `go run ./cmd/ocr-lambda` → gửi cả 5 ảnh (binary PNG + JSON Base64) → đối chiếu `example/labels.json`.
   - Lambda Function URL: gửi cùng 5 ảnh, kiểm tra `full_text`, `digits`, `word`, `confidence`, latency, cold start.
6. Cập nhật `README.md`: mô tả định dạng ảnh hỗ trợ (3 chữ số + 1 từ chỉ số), cách chạy benchmark `example/`, biến môi trường mới, kích thước layer.

---

## 5. Danh sách file dự kiến thay đổi / thêm mới

| File | Hành động | Nội dung chính |
|---|---|---|
| `example/labels.json` | **Mới** | Nhãn ground truth 5 ảnh mẫu (người dùng xác nhận) |
| `internal/ocr/preprocess.go` | Sửa | Khử nhiễu thành phần liên thông giữ dấu, crop + padding, upscale ≥ 64–80 px, nhị phân hóa |
| `internal/ocr/preprocess_test.go` | **Mới** | Test tiền xử lý với ảnh 100×15 trong suốt + nhiễu |
| `internal/ocr/constrained.go` | **Mới** | Lexicon 10 từ, tách vùng số/từ, template/kNN chữ số, template 10 từ, ghép + validate regex |
| `internal/ocr/constrained_test.go` | **Mới** | Test validate, tách vùng, decode với ảnh tổng hợp |
| `internal/ocr/tesseract.go` | Sửa | `Options.Whitelist`, đọc TSV confidence, default `lang=vie+eng` / `psm=7`, fallback lang |
| `internal/ocr/templates/*` (nếu dùng) | **Mới** | Template chữ số/từ hoặc file trọng số nhỏ (nhúng bằng `//go:embed`) |
| `internal/handler/handler.go` | Sửa | Thêm `digits`, `word`, `confidence` vào response; mode constrained/auto; cập nhật demo HTML |
| `internal/handler/handler_test.go` | Sửa | Test response mới + mode constrained, giữ test cũ |
| `internal/ocr/examples_test.go` hoặc `cmd/ocr-bench/main.go` | **Mới** | Benchmark trên `example/` (Exact Match, CER, latency) |
| `scripts/test_examples.ps1` | **Mới** | Script chạy nhanh benchmark/gọi server local |
| `scripts/build_al2023_layer_cloudshell.sh` | Sửa | Dùng `tessdata_best` (+ model tự train nếu có) |
| `README.md` | Sửa | Mô tả định dạng, cấu hình mới, benchmark, layer |

---

## 6. Tiêu chí nghiệm thu

- ✅ **5/5 ảnh** trong `example/` cho kết quả đúng sau chuẩn hóa (lowercase, trim, gộp khoảng trắng), khớp `example/labels.json` và regex `^[0-9]{3}\s+(không|một|hai|ba|bốn|năm|sáu|bảy|tám|chín)$`.
- ✅ Nếu có thêm bộ ảnh held-out cùng nguồn: **≥ 95% exact-match** trên ≥ 50–100 ảnh.
- ✅ `go test ./...` và `go vet ./...` xanh (bao gồm toàn bộ test cũ trong `handler_test.go`).
- ✅ Giữ nguyên kiến trúc: `CGO_ENABLED=0`; không ghi `/tmp`; ảnh xử lý trên RAM; API/Lambda Function URL/auth/giới hạn dung lượng không đổi; chi phí vẫn trong Always Free ($0).
- ✅ Thời gian xử lý mục tiêu < 1–2 s/ảnh khi chạy local (và nằm trong timeout Lambda 10 s).
- ✅ Tương thích ngược: response vẫn có `full_text`, `lines`, `image_width`, `image_height`, `processing_ms`; các trường mới là bổ sung (`omitempty`).
- ✅ Tài liệu `README.md` cập nhật hướng dẫn chạy benchmark và cấu hình mới.

---

## 7. Rủi ro & lưu ý

| Rủi ro | Mức độ | Giảm thiểu |
|---|---|---|
| Ảnh chữ 12–15 px, dính nét, nhiều nhiễu hạt → Tesseract đơn thuần gần như không đọc nổi (đã kiểm chứng) | Cao | Bắt buộc dùng decoder ràng buộc (template/lexicon); dự phòng GĐ 3 (kNN/fine-tune) |
| Xóa nhầm dấu tiếng Việt khi khử nhiễu | Cao | Chỉ xóa thành phần nhỏ nằm xa nét chính; giữ thành phần nhỏ sát/in dải chữ; có test riêng |
| Overfit 5 ảnh mẫu | Trung bình | Sinh thêm ảnh cùng nguồn/held-out; ưu tiên generator/font gốc |
| Chưa có nhãn ground truth chuẩn (nhất là 3 chữ số đầu) | Cao (chặn GĐ 0) | Người dùng xác nhận nhãn trước khi đo |
| Khác biệt font giữa ảnh thật và template render | Trung bình | Nếu có font gốc thì dùng đúng font; nếu không, thử nhiều font phổ biến và chọn theo benchmark |
| Tăng thời gian do multi-pass Tesseract | Thấp | Ảnh rất nhỏ (~100×15), mỗi lần gọi ~150–200 ms; giới hạn số pass (2–3) |
| Kích thước layer tăng khi dùng `tessdata_best` / model tự train | Thấp | Tổng ~28 MB (best) + vài MB model, vẫn << giới hạn 50 MB zip / 250 MB giải nén |
| Xung đột biến thể tiếng Việt (`năm`/`lăm`, `bốn`/`tư`) | Thấp | Xác nhận với người dùng, cập nhật lexicon cho khớp generator |
| Môi trường train `tesstrain` cần Linux/WSL/Docker | Thấp | Chỉ dùng ở GĐ 3 nếu cần; file `.traineddata` thành phẩm độc lập nền tảng |

---

## 8. Phụ lục — Lệnh kiểm chứng nhanh

**Chạy test hiện có:**
```powershell
go test ./...
```

**Chạy server local và gọi thử 1 ảnh:**
```powershell
$env:ADDR = "127.0.0.1:8080"
$env:TESSERACT_LANG = "vie+eng"
$env:TESSERACT_PSM = "7"
go run ./cmd/ocr-lambda
# terminal khác:
curl.exe -s -X POST "http://127.0.0.1:8080/api/v1/ocr?lang=vie+eng&psm=7" `
  -H "Content-Type: image/png" `
  --data-binary "@example\mau1.png"
```

**Gửi JSON Base64:**
```powershell
$b64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes("example\mau1.png"))
$body = @{ image_base64 = $b64; lang = "vie+eng"; psm = 7 } | ConvertTo-Json
curl.exe -s -X POST "http://127.0.0.1:8080/api/v1/ocr" `
  -H "Content-Type: application/json" `
  -d $body
```

**Build gói Lambda:**
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build_windows.ps1 -Arch arm64
```
