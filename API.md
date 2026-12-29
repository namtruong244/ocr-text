
## 1. Tổng quan

```
Game                         API của anh/chị                Người giải
 | -- POST ảnh captcha ---------> | lưu lại, báo có captcha --> |
 | <------------- 202 ----------- |                             |
 | -- GET ?id=... --------------> |                             |
 | <------ 204 (chưa có) -------- | <------ gõ kết quả -------- |
 | -- GET ?id=... --------------> |                             |
 | <------ 200 + kết quả -------- |                             |
 | điền vào ô nhập, bấm OK        |                             |
```

Game chỉ cần **một địa chỉ** với hai phương thức:

| Endpoint | Ai gọi | Mục đích |
|---|---|---|
| `POST /captcha` | Game | Gửi ảnh |
| `GET /captcha?id=<id>` | Game | Hỏi kết quả |

Phần cho người giải (trang web, bot Telegram, app...) anh/chị làm tùy ý, game không gọi tới. Mục 5 có gợi ý.

Đường dẫn `/captcha` chỉ là ví dụ. Game dùng đúng địa chỉ đã nhập trong menu, ví dụ `http://127.0.0.1:8258/captcha?key=abc123`.

## 2. POST – gửi ảnh

### Input

```
POST /captcha?key=abc123
Content-Type: application/json; charset=utf-8
```

```json
{
  "id": "1798520000000-7",
  "nick": "tennick",
  "prompt": "Mời nhập mã pin :",
  "image": "iVBORw0KGgoAAAANSUhEUg..."
}
```

| Trường | Kiểu | Mô tả |
|---|---|---|
| `id` | chuỗi | Mã duy nhất của captcha này. Không suy đoán gì từ định dạng, chỉ lưu và so khớp nguyên văn |
| `nick` | chuỗi | Nick đang gặp captcha, để phân biệt khi chạy nhiều nick |
| `prompt` | chuỗi | Câu hỏi server game hiển thị |
| `image` | chuỗi | Ảnh gốc, thường là PNG, mã hóa base64. Không có tiền tố `data:image/png;base64,` |

Ảnh mã PIN thật có cỡ 100×15, đen trắng, có chấm nhiễu, gồm các chữ số chồng nhau rồi tới một số viết bằng chữ ("không", "chín"...). Nên phóng to 4–6 lần khi hiển thị. Xem mẫu trong thư mục `captcha_mau`.

### Output

| Mã | Body | Game hiểu là |
|---|---|---|
| `202` (nên dùng) hoặc mã 2xx khác | trống | Đã nhận, bắt đầu hỏi kết quả bằng GET |
| `200` | có kết quả, dạng như mục 3 | Dùng luôn, không cần GET |
| Mã khác hoặc lỗi mạng | bất kỳ | Gửi thất bại, 10 giây sau gửi lại |

**Game có thể gửi lại cùng một `id`.** API phải coi đó là cùng một captcha: không tạo bản ghi mới, không xóa kết quả đã nhập.

**Khi POST đã thành công, game không gửi lại ảnh nữa.** Nếu API khởi động lại và mất dữ liệu, captcha đó sẽ chờ tới hết 5 phút. Nên lưu ra file hoặc database nếu API hay khởi động lại.

## 3. GET – lấy kết quả

### Input

```
GET /captcha?key=abc123&id=1798520000000-7
```

Game gọi khoảng 3 giây một lần. Nếu địa chỉ đã có dấu `?` thì `id` được nối bằng `&`, ngược lại nối bằng `?`.

### Output

| Tình huống | Mã | Body |
|---|---|---|
| Đã có kết quả | `200` | `{"answer":"X7K2P"}` hoặc chỉ `X7K2P` |
| Chưa có | `204` | trống |
| Chưa có (cách khác) | `200` | trống, hoặc `{"answer":""}`, hoặc `{"answer":null}` |
| Không tìm thấy `id` | `404` | bất kỳ. Game vẫn tiếp tục hỏi |

Quy tắc với kết quả:

- Tối đa 64 ký tự, khoảng trắng đầu và cuối được bỏ.
- Giữ nguyên chữ hoa/thường như người giải nhập.
- Dùng UTF-8, toàn bộ body không quá 4 KB.
- **Không trả thông báo dạng chữ** như `pending` hay `not found` với mã 200, vì game sẽ tưởng đó là kết quả. Hãy dùng 204 hoặc JSON.
- Nên dùng dạng JSON. Với dạng chữ, kết quả bắt đầu bằng `<`, `[` hoặc `{` sẽ không được nhận đúng.
- Trả lại cùng kết quả nếu game hỏi nhiều lần. Không xóa ngay sau lần đọc đầu, vì phản hồi có thể bị mất giữa đường.

## 4. Thời gian

| Việc | Giá trị |
|---|---|
| Hỏi kết quả | 3 giây một lần |
| Gửi lại khi POST lỗi | 10 giây một lần |
| Game chờ tối đa | 5 phút kể từ lúc captcha hiện |
| Nên giữ dữ liệu trên API | 10 phút rồi xóa |

- 5 phút là giới hạn của Auto. Server game có thể hết hạn captcha sớm hơn, nên giải càng nhanh càng tốt.
- Quá 5 phút, Auto dừng kim cương. Game **không** báo cho API biết đã hủy.
- Nhập sai thì server game có thể gửi captcha mới. API sẽ nhận một POST mới với `id` khác.
- Nếu người dùng tự gõ trong game trước, game ngừng hỏi và bỏ qua kết quả từ API.

## 5. Gợi ý phần cho người giải

Có sẵn mẫu chạy được: `captcha_server.py` (chỉ cần Python 3). Mẫu này có trang web để gõ kết quả, dùng tạm được trong lúc chưa làm API riêng. So với bảng dưới, mẫu không có `GET /pending`, và dữ liệu mất khi tắt.

```
python captcha_server.py                               (game và trình duyệt cùng máy)
python captcha_server.py --host 0.0.0.0 --key MATKHAU  (máy khác gọi vào)
```

Khi chạy, chương trình in ra địa chỉ nhập vào game và địa chỉ trang để gõ kết quả.

Game không phụ thuộc vào phần này. Một thiết kế tối thiểu:

| Endpoint | Input | Output |
|---|---|---|
| `GET /` | – | Trang web hiện ảnh đang chờ và ô nhập |
| `GET /pending` | – | `200` với `[{"id","nick","prompt","image","age"}]`, `age` tính bằng giây |
| `POST /answer` | `{"id":"1798520000000-7","answer":"X7K2P"}` | `200` đã lưu, `404` không có `id`, `400` kết quả trống hoặc quá dài |

Dữ liệu cần lưu cho mỗi captcha:

| Trường | Ghi chú |
|---|---|
| `id` | Khóa chính |
| `nick`, `prompt`, `image` | Từ POST |
| `created_at` | Để tính tuổi và xóa sau 10 phút |
| `answer` | Trống cho tới khi người giải nhập |

Nên có âm báo hoặc thông báo đẩy, vì chỉ có 5 phút.

## 6. Bảo mật

- Đặt một khóa bí mật trong địa chỉ (`?key=...`) và trả `401` hoặc `403` nếu sai. Kiểm tra khóa ở **mọi** endpoint, kể cả phần cho người giải.
- Nếu API chạy cùng máy với game, chỉ mở ở `127.0.0.1`.
- Nếu mở ra Internet, nên dùng HTTPS. Với HTTP, khóa và tên nick đi qua mạng không được mã hóa. Hỗ trợ HTTPS còn tùy trình giả lập, cần thử trước.
- Giới hạn kích thước body, ví dụ 2 MB.
- `nick` và `prompt` là dữ liệu từ bên ngoài, phải escape khi đưa lên trang web.
- Trả kết quả trực tiếp, không dùng chuyển hướng (301/302).

## 7. Tự kiểm tra API

Tạo file `test.json` (ảnh PNG 1×1):

```json
{"id":"test-1","nick":"thu","prompt":"Nhập mã","image":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="}
```

Chạy lần lượt trong Command Prompt:

```
curl -i -X POST "http://127.0.0.1:8258/captcha?key=abc123" -H "Content-Type: application/json" --data-binary @test.json
curl -i "http://127.0.0.1:8258/captcha?key=abc123&id=test-1"
```

Lần GET này phải trả `204`. Nhập kết quả ở phần người giải rồi chạy lại GET, phải thấy `200` kèm kết quả.

**Danh sách cần đạt**

- [ ] POST trả 2xx với body trống
- [ ] GET trước khi giải trả 204
- [ ] GET sau khi giải trả 200 kèm kết quả, gọi nhiều lần vẫn giống nhau
- [ ] POST lại cùng `id` không làm mất kết quả
- [ ] Sai `key` trả 401 hoặc 403
