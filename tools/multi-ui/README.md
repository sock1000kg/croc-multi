# multi-ui: giao diện web cho multi-send

Giao diện web chạy trên máy của bạn để gửi một file cho nhiều người và nhận file,
không cần gõ lệnh croc. Web chỉ mở ở `127.0.0.1`, nên máy khác không vào được.
Mỗi người, dù gửi hay nhận, tự chạy multi-ui trên máy mình. Dữ liệu đi qua relay
nhóm hoặc qua croc 1-1 như khi dùng lệnh croc.

## Cần có

- Go 1.27 trở lên (<https://go.dev/dl/>).
- Repo này, đã clone về.
- Địa chỉ relay nhóm (mặc định `4.194.10.64:9009`) và **mật khẩu relay**: hỏi người
  quản lý relay. Người gửi và mọi người nhận phải dùng cùng relay và cùng mật khẩu.

## Chạy

- **Windows:** bấm đúp vào `tools\multi-ui\start.cmd`.
- **Linux, macOS:** chạy `sh tools/multi-ui/start.sh`.

Trình duyệt sẽ tự mở <http://127.0.0.1:8088>. Lần đầu mất khoảng một phút để build croc
từ chính repo này vào `bin/multi-ui/`; các lần sau gần như mở ngay. Chạy lại khi web
đang mở thì nó chỉ mở lại tab trình duyệt. Muốn thoát thì đóng cửa sổ terminal (hoặc
bấm Ctrl+C). Các phiên croc đang chạy sẽ dừng theo.

Muốn thử trên một máy mà không cần relay nhóm: chạy relay riêng bằng
`bin\multi-ui\croc.exe --pass matkhau relay`, rồi trong web nhập relay `127.0.0.1:9009`
và mật khẩu `matkhau`.

Cũng chạy được bằng `go run ./tools/multi-ui` trong thư mục repo.

Các tùy chọn (thêm sau lệnh, ví dụ `start.cmd -addr 127.0.0.1:8089`):

| Tùy chọn | Ý nghĩa |
|---|---|
| `-addr 127.0.0.1:8089` | Đổi cổng, khi 8088 đã có chương trình khác dùng |
| `-open=false` | Không tự mở trình duyệt |
| `-croc ĐƯỜNG_DẪN` | Dùng một croc có sẵn thay vì build từ repo |

## Gửi

1. Chọn tab **Gửi**.
2. Giữ nguyên relay nhóm và nhập **mật khẩu relay** (chỉ cần nhập một lần, multi-ui nhớ
   trên máy này).
3. Chọn file hoặc thư mục.
4. Đặt số người nhận tối đa.
5. Chọn đường gửi. Nếu không chắc, giữ **Tự động**.
6. Muốn tự quyết ai được nhận thì bật **Duyệt từng người nhận**: mỗi người nhập đúng
   code sẽ hiện ở đầu phiên gửi với hai nút **Cho nhận** và **Từ chối**.
7. Bấm **Bắt đầu gửi**, rồi gửi **code** cho mọi người.

Giữ multi-ui chạy cho tới khi người cuối cùng nhận xong. Khi người gửi thoát, phòng
đóng lại và relay xóa dữ liệu.

## Nhận

1. Chọn tab **Nhận**.
2. Dùng cùng relay và mật khẩu relay với người gửi.
3. Dán code người gửi đưa.
4. Nhập tên của bạn và chọn thư mục lưu.
5. Bấm **Bắt đầu nhận**.

Bạn có thể vào lúc nào cũng được, miễn là người gửi còn online. Nếu bị rớt mạng giữa
chừng, bấm **Nhận tiếp** (hoặc nhận lại với cùng mã và cùng thư mục): phần đã tải
được giữ lại.

## Lỗi thường gặp

| Hiện tượng | Cách xử lý |
|---|---|
| `không mở được 127.0.0.1:8088` | Cổng 8088 đang bị chương trình khác dùng. Thêm `-addr 127.0.0.1:8089` |
| `Can cai Go truoc` | Cài Go rồi chạy lại `start.cmd` |
| Sai mật khẩu relay | Nhập đúng mật khẩu ở ô **Mật khẩu relay** |
| Không kết nối được tới relay | Relay chưa chạy hoặc sai địa chỉ |
| Code đang được một người gửi khác dùng | Bấm tạo code mới rồi gửi lại |
| Phòng đã đủ người nhận | Người gửi đặt số người nhận tối đa thấp hơn số người vào |
| Dữ liệu lớn hơn bộ đệm đĩa của relay | Relay chỉ giữ phòng tới một dung lượng nhất định (tổng dung lượng hiện dưới danh sách file). Bớt file, chia thư mục ra gửi nhiều lần, hoặc nhờ người quản lý relay tăng giới hạn |
| Thư mục lưu đã có file cùng tên | Chọn thư mục lưu khác, hoặc xóa hay đổi tên file cũ |
| Người nhận đứng ở "Đang tìm người gửi" | Sai code, relay hoặc mật khẩu; hoặc người gửi đã gửi xong và đóng phòng |
| Croc 1-1 chậm | Không đi thẳng được nên croc đi qua relay công cộng của croc. Chọn **Tự động** hoặc **Chỉ qua relay** |
| Không tự mở trình duyệt | Tự mở địa chỉ in trong terminal |

Khi một phiên lỗi, nhật ký croc của phiên đó tự mở ra. Lỗi croc chưa có bản dịch được
hiện nguyên văn, có chữ "croc báo lỗi:" ở đầu.

## Cho người sửa croc

`index.html` đọc dòng chữ croc in ra. Các câu nó dựa vào được liệt kê trong
`croc_messages_test.go`; đổi câu chữ của croc mà không sửa `index.html` thì
`go test ./tools/multi-ui` báo lỗi.
