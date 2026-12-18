# Tổng quan `multi-send` & Hướng dẫn phân công 4 người

## Phần 1. Tổng quát use case và feature

### Người dùng là ai & ý nghĩa của cải tiến

Bình thường người ta dùng `croc` vì muốn gửi file giữa hai máy **mà không phải đẩy lên dịch vụ cloud trung gian** (Google Drive, Zalo, WeTransfer):
- **Riêng tư & chống nghe lén:** dữ liệu được mã hóa đầu cuối từ mã 3 từ (PAKE + AES-256-GCM), máy chủ relay không đọc được nội dung và không lưu lại file lâu dài.
- **Tiện & không giới hạn dung lượng:** gõ 1 lệnh là gửi, đi thẳng LAN/P2P nếu được, rớt mạng thì nối lại.

Sang **`multi-send` (1 gửi → N nhận)**, **lõi bảo mật và triết lý "không phụ thuộc cloud bên thứ ba" vẫn được giữ nguyên**, nhưng **ngữ cảnh sử dụng (use case) mở rộng sang gửi theo nhóm / lớp học / team nội bộ** (ví dụ: giảng viên phát dataset/máy ảo cho 20 sinh viên trong lớp, hoặc dev gửi bản build/log nặng cho cả nhóm):
- **Bảo mật vẫn giữ nguyên (và còn chặt hơn ở chỗ quản lý phòng):** mọi file vẫn mã hóa đầu cuối bằng AES-256-GCM, relay/hub chỉ thấy byte được mã hoá, và bộ đệm tạm trên relay **bị xóa ngay khi người gửi thoát** (không phải kho lưu trữ). Vì nhiều người có thể cùng vào một phòng, nhóm bổ sung thêm `--approve` (duyệt tay từng người nhận), và `doneToken` chống relay giả mạo kết quả.
- **Giải quyết bài toán mà `croc` 1-1 không làm tốt:** dùng `croc` 1-1 gửi cho N người thì vừa phải đọc N mã khác nhau, vừa tốn N× băng thông tải lên của máy gửi. Với `multi-send`, người gửi chỉ phát **1 mã duy nhất**, hệ thống tự cân bằng giữa **đẩy 1 lần lên hub đệm đĩa** (tiết kiệm upload, ai vào muộn hay rớt mạng cũng tự tải theo tốc độ riêng) và **tự tách sang `croc` 1-1** (tận dụng LAN/P2P khi đường relay nghẽn hoặc khi file lớn hơn ổ đĩa relay).

### Kiến trúc lai (Hybrid) hoạt động thế nào?

1. **Hub có bộ đệm đĩa (`src/multihub` + `src/multispool`) làm đường mặc định và "bàn điều khiển" (control plane):**
   - Máy gửi đẩy **1 bản mã hóa duy nhất** vào file đệm `*.spool` trên đĩa relay (không có phòng chờ — mở lệnh là tải lên luôn).
   - Mỗi người nhận tự đọc từ file đệm ở tốc độ riêng; người chậm không kéo chậm người nhanh, vào muộn hay rớt mạng vẫn nối tiếp được.
   - Khi người gửi thoát, relay xóa sạch file đệm ngay lập tức trước khi báo `sender-gone`.
2. **Tự động tách người nhận sang tiến trình con `croc` 1-1 (`--route auto`, `src/multidirect`):**
   - Relay báo số byte thực tế về cho máy gửi mỗi 2 giây (`STATS`).
   - Nếu máy gửi thấy người nhận cùng mạng LAN (trùng IP công khai), hoặc thấy đường ra của relay ($y$) đang nghẽn trong khi đường tải lên của mình ($x$) còn dư, nó **tách từng người nhận** sang một phiên `croc` 1-1 riêng (đi LAN, Tailcat trực tiếp, hoặc relay công cộng của `croc`).
   - Sau 15 giây, máy gửi kiểm tra lại tốc độ của phiên 1-1 đó: nếu không nhanh hơn hub thì **kéo người đó quay về hub** mà không mất dữ liệu (cả hai đường ghi chung một định dạng file dở trên đĩa).
   - Dù dữ liệu đang đi đường 1-1, **kết nối hub vẫn giữ mở** để điều khiển (đổi đường, nhận `done`, hoặc ngắt toàn bộ tiến trình con khi người gửi thoát).
3. **`--route direct` (bỏ đệm đĩa) & `--max-direct` (giới hạn phiên 1-1 song song):**
   - File lớn hơn ổ đĩa relay? Dùng `--route direct`: máy gửi báo `totalSize = 0` khi `JOIN` và bỏ qua việc tải lên hub, biến hub thành bàn điều phối thuần túy.
   - `--max-direct` (mặc định **4**, `0` = không giới hạn) giới hạn số tiến trình con `croc` 1-1 chạy cùng lúc bằng hàng đợi FIFO trên máy gửi, tránh làm nghẽn upload hay Wi-Fi khi nhiều người vào cùng lúc.

---

## Phần 2. Phân công tìm hiểu sâu & Chứng minh cơ chế

Bốn mảng dưới đây chia theo luồng chạy tự nhiên, **ở mức cao nhất** để mọi người phải tự đọc và hiểu nó triển khai thế nào. Mỗi người hiểu đầu vào/đầu ra của mình và cách nó được sử dụng bởi các phần khác mà không cần hiểu sâu về phần khác. Mỗi người đều có vài ví dụ **Cách chứng minh nhanh trên terminal** đi kèm ngay bên dưới, trong lúc tìm hiểu nên nghĩ và bổ sung cách chứng minh các trường hợp khác nếu thấy thầy có thể hỏi. 

Note: Mấy cái log có thể viết thẳng vào code (TUI hoặc fmt.Println) rồi commit lên cho tiện, miễn sao lúc thầy hỏi thì biết chỉ ra vị trí, thay đổi log, chạy use case và giải thích tại sao cái log đấy chứng minh được cơ chế của mình. Khi test thì có thể dùng cái web-ui local cho tiện (nó có nút "Nhật kí croc" để show TUI của người nhận và gửi) Những gì muốn note lại hoặc bổ sung có thể tạo riêng một file bên cạnh file này.

---

### Dat: Điểm vào CLI, Rẽ nhánh Relay, Giao thức Khung & Bảo mật

**Phạm vi đọc code:** [`src/cli/multi.go`](../../src/cli/multi.go), [`src/tcp/tcp.go`](../../src/tcp/tcp.go) (dòng 603), [`src/tcp/multi_room.go`](../../src/tcp/multi_room.go), [`src/multiwire/`](../../src/multiwire/), [`src/multisession/`](../../src/multisession/).

1. **Đăng ký từ CLI:**
   - `registerMulti(app)` trong `src/cli/multi.go` gắn các cờ vào `croc send` (`--receivers`, `--approve`, `--route`, `--max-direct`) và cờ toàn cục (`--multi`, `--name`).
   - `croc send --receivers N`: kiểm tra `c.Int("receivers") > 0` → rẽ vào `sendMulti`.
   - `croc --multi`: kiểm tra `c.Bool("multi")` → rẽ vào `receiveMulti` (trên Unix bắt buộc truyền code qua biến môi trường `CROC_SECRET` hoặc nhập tay để không lộ trong danh sách tiến trình `ps`).
2. **Cách client báo cho relay biết đây là phòng `multi`:**
   - Cả gửi lẫn nhận gọi `multisession.Dial(...)` (`src/multisession/link.go`).
   - Dùng lại nguyên bắt tay relay gốc trên cổng TCP 9009 (`tcp.ConnectToTCPServerControlContext`), chỉ gắn tiền tố **`"multi:"`** trước tên phòng (`"multi:" + parts.RoomName`).
   - Trên relay (`src/tcp/tcp.go:603`), ngay sau khi kiểm tra mật khẩu relay xong, một dòng `if isMultiRoom(room)` rẽ sang `serveMultiRoom` (`src/tcp/multi_room.go`): áp giới hạn **120 lượt/phút** theo IP & theo phòng (để cả lớp chung NAT không bị chặn), trả `"ok"`, rồi giao socket cho `multihub.Serve`.
   - Client gửi khung `JOIN` và chờ `JOIN_ACK` tối đa 5 giây; nếu nối nhầm relay `croc` cũ thì báo `ErrNotMultiRelay`.
3. **Giao thức khung `src/multiwire`:**
   - Mọi thứ đi chung trên **1 kết nối TCP duy nhất** (trong khung `src/comm` ≤ 64 KB) với header 6 byte:
     `type (u8) | flags (u8) | from (u16) | to (u16) | payload`.
   - 12 loại khung: `JOIN`, `JOIN_ACK`, `MEMBER_JOINED`, `MEMBER_LEFT`, `DIRECT`, `DATA`, `PING`, `ERROR`, `KICK`, `START`, `STOP`, `STATS`.
   - `multiwire.RecordIndex(sizes, fileIdx, offset)` (`src/multiwire/index.go`): hàm duy nhất đổi vị trí byte trong file sang số thứ tự bản ghi `k` trên spool.
4. **Bảo mật 2 tầng khóa, chia mảnh manifest & chống làm phiền (`src/multisession/session.go`):**
   - **Không dùng RSA** — dùng lại `src/pakekey` (**SPAKE2 trên đường cong `p256` + HKDF-SHA256**) và `src/crypt` (**AES-256-GCM**).
   - **Tầng 1 (`pairKey`):** Người gửi chạy PAKE **riêng với từng người nhận** qua `DIRECT` (`pake1` → `pake2` → `pake-confirm`), gắn phòng `"multi:<RoomName>/<memberID>"` để chống phát lại giữa các người nhận. Mỗi người có hạn **10 giây** cho PAKE.
   - **Tầng 2 (`dataKey`):** Người gửi sinh một `dataKey` ngẫu nhiên 32 byte chung cả phiên, gói `{"t":"session", "confirm":..., "dataKey":..., "files":[...], "doneToken":...}` thành JSON rồi mã hóa bằng `pairKey` của từng người. Nhờ vậy file chỉ mã hóa **1 lần** mà relay vẫn mù hoàn toàn.
   - **Chia mảnh manifest > 64 KB (`sendEncryptedSession` / `recvEncryptedSession`):** Nếu bản mã `session` ≤ 64 KB → gửi 1 khung như cũ (tương thích ngược 100%). Nếu gửi thư mục hàng nghìn file (> 64 KB) → tự cắt bản mã thành từng mảnh 40 KB bọc trong `{"t":"session-part","i":...,"n":...,"b":"<base64>"}` (tối đa 256 mảnh ≈ 10 MiB), đầu nhận ghép lại rồi mới đưa cho `crypt.Decrypt`.
   - **`doneToken`:** `HMAC-SHA256(HKDF(dataKey), memberID)` gửi trong `session` đã mã hóa; lúc xong người nhận trả lại token trong `done`, người gửi kiểm bằng `CheckDoneToken` (không cần lưu map) để hub không giả mạo được `done`.
   - **Chống đoán mã & duyệt tay:** `guessLimiter` theo phòng (sai 10 lần liên tiếp, hồi 1 lượt mỗi 30 giây → hết lượt trả `reject: busy` + `KICK` trước PAKE mà không làm gián đoạn người đã vào), `--approve` duyệt tay, và `KICK`.

#### Ví dụ cách chứng minh nhanh (cố tự nghĩ thêm trường hợp để chuẩn bị trc)
- **Chứng minh relay rẽ nhánh vào `multi:`:**
  - *Tạo kịch bản:* chạy bất kỳ lệnh `croc send --receivers 1 <file>` nào tới relay Azure.
  - *Chứng minh:* xem log relay thấy `multi room <id> created ...`, hoặc chèn 1 dòng ở [`src/tcp/tcp.go:603`](../../src/tcp/tcp.go#L603):
    ```go
    fmt.Println("relay branched to multi room:", room)
    ```
- **Chứng minh chia mảnh `session-part` (manifest > 64 KB):**
  - *Tạo kịch bản:* chỉ kích hoạt khi thư mục có **khoảng 1.000+ file**. Tạo nhanh trong 1 giây bằng `mkdir /tmp/many && touch /tmp/many/f{1..1200}.txt` rồi gửi `/tmp/many` (hoặc gửi thẳng 1 thư mục nhiều file có sẵn).
  - *Chứng minh:* chèn 1 dòng trong `sendEncryptedSession` ([`src/multisession/session.go`](../../src/multisession/session.go#L254)):
    ```go
    fmt.Println("session split into parts:", total, "total bytes:", len(encrypted))
    ```
- **Chứng minh `doneToken` được kiểm tra:**
  - *Tạo kịch bản:* chạy 1 phiên gửi bình thường tới khi người nhận báo xong.
  - *Chứng minh:* chèn 1 dòng ngay sau `CheckDoneToken` ở [`src/multisend/client.go`](../../src/multisend/client.go#L202):
    ```go
    fmt.Println("doneToken verified for member:", e.id)
    ```

---

### Thuan: Relay Hub & Bộ đệm đĩa (`multispool`)

**Phạm vi đọc code:** [`src/multihub/`](../../src/multihub/) (`hub.go`, `sender.go`, `receiver.go`, `stats.go`, `conn.go`), [`src/multispool/spool.go`](../../src/multispool/spool.go).

1. **Đăng ký & tiếp nhận kết nối (`hub.go`):**
   - `croc relay` khởi tạo `multihub.Hub` với các cờ `--multi-max-receivers` (16), `--multi-stall-timeout` (30 s), `--multi-spool-dir`, `--multi-spool-max-gb` (5), `--multi-room-max-gb`, `--multi-spool-min-free-mb` (512).
   - Mọi kết nối vào `Hub.Serve` được bọc `idleConn` (60 giây im lặng là đóng) và bắt buộc gửi khung đầu là `JOIN`: `RoleSender` → `serveSender` (`memberID = 1`), `RoleReceiver` → `serveReceiver` (`memberID = 2, 3, ...`).
2. **Mở phòng, giữ chỗ đĩa & tự xóa (`sender.go`, `multispool/spool.go`):**
   - `serveSender` gọi `hub.openSpool(roomName, totalSize)` → `multispool.Manager.Open` tính `Reservation(total) = total + total/100 + 1 MiB`, kiểm tra `MaxRoomBytes`, `MaxTotalBytes - reserved`, và chỗ trống thật trên ổ đĩa qua `src/diskusage` (`MinFreeBytes`). Không đủ chỗ thì trả `ERROR bad-frame` ("file larger than this relay's buffer") và đóng ngay.
   - Với `--route direct`, người gửi báo `totalSize = 0` nên chỉ giữ 1 MiB danh nghĩa và không ghi `DATA` nào xuống đĩa.
   - Ngay sau khi mở spool, `serveSender` đặt `defer` gọi **`spool.Close()` trước**, rồi mới xóa phòng và gửi `ERROR sender-gone`. `Spool.Close()` đánh thức mọi reader, đóng file, gọi `os.Remove(s.path)` xóa file `*.spool`, và trả quota. Nếu relay bị sập nguồn đột ngột, `NewManager` quét xóa mọi file `*.spool` sót lại lúc relay khởi động lại.
3. **Ghi bản mã & đọc độc lập theo từng người nhận:**
   - Khi người gửi đẩy `DATA`, `serveSender` gọi `spool.Append(...)` ghi nguyên bản mã xuống đĩa **không qua buffer RAM** (`len u32 | payload`), lưu offset vào mảng `s.offsets` trên RAM (~256 KB/GiB), rồi đóng & tạo mới kênh `s.notify` để đánh thức các reader đang chờ.
   - Mỗi người nhận có 1 goroutine ghi riêng (`receiver.go`): ưu tiên gửi **khung điều khiển** (`JOIN_ACK`, `DIRECT`, `PING`, `ERROR`; hàng đợi 64 khung) trước, rồi mới đọc bản ghi tiếp theo từ `spool.NewReader(fromRecord).Next(ctx)` sau khi có lệnh `START(id, k)`.
   - Nhận `STOP(id)` thì ngừng gửi `DATA` ngay nhưng vẫn chuyển `DIRECT`. Nếu một lần ghi bị kẹt quá `--multi-stall-timeout` (30 s), hub đóng riêng người đó và báo `MEMBER_LEFT (LeftSlow)` — không kéo chậm người khác.
4. **Giữ sống (`PING`) & Bộ đếm thô (`STATS`):**
   - Hub gửi `PING` mỗi 15 giây (client phải echo `PING` để giữ kết nối qua NAT khi đang chờ hoặc đang chạy croc 1-1).
   - `stats.go`: mỗi **2 giây** từ lúc phòng mở (kể cả khi chưa có ai vào), hub gửi khung `STATS` chứa tổng byte `ingestBytes` và `deliveredBytes` của từng người nhận. **Hub không tính tốc độ hay quyết định đường đi** — chỉ báo số đếm thô.

#### Ví dụ cách chứng minh nhanh (cố tự nghĩ thêm trường hợp để chuẩn bị trc)
- **Chứng minh file đệm `*.spool` bị mã hóa (relay không đọc được):**
  - *Tạo kịch bản:* tạo 1 file text rõ chữ (`echo "DAY LA NOI DUNG RO" > test.txt`) rồi chạy `croc send --receivers 1 --route hub test.txt` (**chưa** cho người nhận vào để phòng mở lâu dễ mở file).
  - *Chứng minh:* SSH lên Azure VM, mở thẳng file trong `/mnt/croc-spool/` bằng `sudo nano /mnt/croc-spool/*.spool` (Ubuntu trên Azure có sẵn `nano`) → thấy toàn ký tự rác, không thấy `"DAY LA NOI DUNG RO"` hay tên `test.txt`. Hoặc chèn 1 dòng tạm ở [`src/multihub/sender.go:139`](../../src/multihub/sender.go#L139):
    ```go
    fmt.Println("hub got encrypted chunk:", len(f.Payload), "preview:", string(f.Payload[:20]))
    ```
- **Chứng minh file đệm bị xóa sạch khi người gửi thoát:**
  - *Tạo kịch bản:* dùng luôn phiên `--route hub` đang mở ở trên, sau đó cho người nhận tải xong hoặc bấm **Ctrl+C** ở máy gửi.
  - *Chứng minh:* gõ `sudo ls -lh /mnt/croc-spool` **lúc đang gửi** → thấy file `*.spool`; ngay sau khi máy gửi thoát, gõ lại `sudo ls -lh /mnt/croc-spool` → thư mục trống trơn. Hoặc chèn 1 dòng ngay sau `os.Remove(s.path)` ở [`src/multispool/spool.go:283`](../../src/multispool/spool.go#L283):
    ```go
    fmt.Println("spool deleted:", s.path)
    ```

---

### Long: Người gửi, Điều phối tuyến & Tiến trình con `croc` 1-1

**Phạm vi đọc code:** [`src/multisend/`](../../src/multisend/) (`client.go`, `sender.go`, `join.go`, `manifest.go`, `direct.go`, `route.go`, `approve.go`, `types.go`), [`src/multidirect/multidirect.go`](../../src/multidirect/multidirect.go), [`src/croc/status_file.go`](../../src/croc/status_file.go).

1. **Khởi tạo & kiểm tra điều kiện 1-1 (`client.go`, `manifest.go`):**
   - `Send()` kiểm tra tham số (`Receivers` 1..255, `MaxDirect >= 0`, `RouteMode`), sinh `dataKey` 32 byte, gọi `buildManifestFull` quét ra danh sách file + `emptyDirs` + `exclusions` (symlink/FIFO bị bỏ qua).
   - Chạy kiểm tra **D21** (`directEligible`) 1 lần: không có symlink ở đối số CLI, `exclusions` không chứa dấu phẩy hay khoảng trắng đầu/cuối, `--exclude-file` < 30.000 ký tự, và chứng minh `croc.GetFilesInfoWithExactExclusionsContext` trả về đúng y hệt danh sách file của manifest.
   - Gọi `multisession.Dial` (`spoolTotal = 0` nếu `--route direct`, ngược lại là `session.TotalSize`).
2. **Bơm dữ liệu lên hub (`sender.go`):**
   - Nếu không phải `--route direct`, chạy ngay goroutine `StreamFiles`: đọc từng file bằng **`io.ReadFull`** để mọi khối (trừ khối cuối) **dài đúng 32 KB** (không nén trên đường hub để `RecordIndex` tính thẳng được từ `offset / 32768`), đi qua `io.TeeReader` tính SHA-256 trong cùng một lượt đọc, mã hóa AES-256-GCM bằng `dataKey`, phát ra `chunk`, `file-end` (kèm SHA-256), và `all-end`.
   - Nếu `--route direct`: bỏ qua `StreamFiles`, đặt `s.uploaded = true` ngay.
3. **Vòng lặp điều phối (`sendCoordinator` trong `client.go` & `join.go`):**
   - Chạy trên **1 goroutine duy nhất**: quản lý `slots` (`receiverID` 16 byte → `*slot` để nối lại nhận đúng chỗ cũ), `members` (`memberID` → `*slot`), `directQueue`, và hàm `detachMember(sl)` dọn sạch kết nối/child/hàng đợi ở một chỗ duy nhất.
   - Lắng nghe đồng thời `upload`, `joins`, `peers`, `stats`, `children`, và `ticker` 1 giây cho tới khi `s.uploaded && s.done >= opts.Receivers`.
4. **Dựng lệnh, chạy & theo dõi tiến trình con `croc` 1-1 (`multidirect` + `status_file.go`):**
   - Chạy chính file thực thi hiện tại (`os.Executable()`) làm **tiến trình con** (không gọi `croc` như thư viện vì `Quiet` tráo `os.Stderr` toàn tiến trình).
   - **Dựng lệnh (`multidirect.go:command`):**
     - `childCode()` gọi `multiDirectCode` (`src/cli/multi.go:138`) đo độ trễ 4 relay công cộng của `croc` (cache sau lần đầu) để sinh mã rơi vào relay công cộng nhanh nhất.
     - Tạo thư mục tạm `/tmp/croc-multi-direct-XXXXXX` (tự xóa khi child thoát).
     - Truyền mã qua env **`CROC_SECRET`**, đặt **`CROC_CONFIG_DIR`** vào thư mục tạm rỗng (tránh dính `--remember`), truyền `--exclude-file`, bỏ `--relay` để dùng relay công cộng của `croc` (không tranh băng thông $y$ của hub nhóm), và đặt env **`CROC_MULTI_STATUS_FILE=<tempDir>/status.json`**.
     - Khởi chạy child gửi **trước** rồi mới gửi `ControlDirect{secret}` cho người nhận.
     - **Vòng đời (D22):** hủy bằng `os.Interrupt` (croc đóng file gọn trong ~0.01 s), quá `WaitDelay = 3s` thì `SIGKILL`.
   - **File trạng thái (`src/croc/status_file.go`):**
     - Thêm `defer c.startStatusFile()()` vào `Send`/`Receive`: chạy `startStatusFile()` ngay lập tức (goroutine ticker **1 giây** ghi đè `{"path":"lan|direct|derp|relay|","bytes":N}` vào `status.json`) và `defer` hàm `stop()` để ghi 1 lần cuối lúc thoát (giữ `lastPath` trước khi Tailcat đóng).
     - `multidirect` đọc `status.json` mỗi giây và đẩy `childEvent` về `sendCoordinator.onChild`.
5. **Hàng đợi FIFO `--max-direct` (`direct.go`):**
   - `activeDirect()` đếm số slot đang có `sl.childCancel != nil`.
   - `enqueueOrMoveDirect`: nếu `maxDirect > 0 && activeDirect() >= maxDirect`, đưa `sl` vào cuối `s.directQueue` (không trùng).
   - `drainDirectQueue`: mỗi khi một child thoát, người nhận xong/rời đi, hay rút về hub, bốc slot đầu hàng đợi ra chạy `moveDirect`.
6. **Thuật toán chọn đường (`route.go`, `direct.go`):**
   - **Ai tính, tính ở đâu:** Máy gửi tự tính hết bằng `rateMeter` (cửa sổ trượt **10 giây**, phủ ≥ 80% cửa sổ):
     - $x$ = tốc độ upload lên hub (từ `STATS.Ingest`, **đóng băng** khi child không phải LAN đầu tiên chạy).
     - $r$ = tốc độ nhận qua hub của từng người (từ `STATS.Delivered`).
     - `directRate` = tốc độ tiến trình con 1-1 (từ `status.json` `Bytes`).
     - $m$ = `internetDirect()` (số slot đang chạy 1-1 **không phải LAN**, vì LAN không tốn upload Internet $x$).
   - **Cùng mạng / LAN (D26):** `sameNetwork(publicHost, e.host)` (trùng IPv4 công khai hoặc IPv6 `/64`, trừ loopback) → `moveLAN` ngay sau `ready`. Sau **15 giây** (`checkLAN`):
     - Nếu `path != "lan" && path != "direct"` (ví dụ CGNAT) → `moveBack(ReasonNotLAN)` **ngay lập tức**.
     - Nếu `1.5 × lanRate < reference` (Wi-Fi nghẽn; `reference` = tốc độ hub cao nhất của người đã quay về từ LAN, hoặc $x$) → rút về **từng người chậm nhất một**, cách nhau ít nhất **15 giây** (`nextLANReturn`).
   - **Khác mạng (`--route auto`, D23 + D25):**
     - Mỗi **10 giây** (`tick`), nếu không có ai đang trong pha kiểm tra 15 giây và `activeDirect() < maxDirect`, `pickMove` chọn người nhận chậm nhất trên hub nếu:
       - `r × 1.5 < x / (m + 2)` (đang tải lên) hoặc `r × 1.5 < x / (m + 1)` (đã tải lên xong), **và**
       - `remaining / r >= 30 giây`.
     - Sau **15 giây** (`keepDirect`): giữ lại nếu **`directRate >= 1.05 × hubRateBefore`**, ngược lại `moveBack(ReasonSlower)` kéo về hub tới hết lượt.
   - **Ép tay:** `--route hub` không đổi ai; `--route direct` dùng `moveFixed` (không kiểm tra 15 s; `direct-failed` thì báo lỗi + `KICK`).
   - *(Bản vá Tailcat đi kèm: gửi lại gói chào "meow" trên DERP mỗi giây trong `internal/tailcat`, tăng `stagedRelayDelay` lên **1 giây** trong `src/croc/tailcat_negotiation.go`; Tailcat chỉ bật từ 128 MiB trở lên.)*

#### Ví dụ cách chứng minh nhanh (cố tự nghĩ thêm trường hợp để chuẩn bị trc)

**Biến đếm chung cực gọn cho các case của Long:** Thêm 1 trường `copiesSent int` vào `sendCoordinator` ([`src/multisend/client.go`](../../src/multisend/client.go#L120)), rồi chèn đúng 2 dòng `fmt.Println`:
- Trong `sendSession` (`client.go`, nhánh `else` ngay trước `StreamFiles`):
  ```go
  s.copiesSent++
  fmt.Println("copies sent:", s.copiesSent, "(-> hub)")
  ```
- Trong `moveDirect` ([`src/multisend/direct.go`](../../src/multisend/direct.go#L104)):
  ```go
  s.copiesSent++
  fmt.Println("copies sent:", s.copiesSent, "(-> 1-1, member:", sl.member, "kind:", kind, ")")
  ```

Từ 2 dòng trên, chứng minh được ngay 4 kịch bản:
- **Chứng minh người gửi chỉ tải lên 1 lần cho N người (`1× upload`):**
  - *Lưu ý điều kiện:* chỉ xảy ra ở **`--route hub`** (hoặc `--route auto` khi máy gửi yếu hơn relay nên không tách ai sang 1-1).
  - *Tạo kịch bản:* chạy `croc send --receivers 3 --route hub <file 50MB>` với 3 máy nhận bất kỳ (Wi-Fi hay 4G đều được).
  - *Chứng minh:* log chỉ in đúng 1 dòng `copies sent: 1 (-> hub)`; TUI cuối phiên in `Tải lên ... (1.001x)` và `uploaded=... ratio=1.001`.
- **Chứng minh edge case `1 + m` bản (m người cùng LAN, còn lại qua hub):**
  - *Tạo kịch bản:* chạy `--route auto` với 3 người nhận: **máy gửi + 1 máy nhận dùng Wi-Fi lớp** (chung IP công khai → LAN), **2 máy nhận còn lại dùng 4G** (khác IP → đi hub).
  - *Chứng minh:* log in đúng 2 dòng: `copies sent: 1 (-> hub)` (cho 2 máy 4G) và `copies sent: 2 (-> 1-1, ...)` (cho máy cùng Wi-Fi) → tổng `1 + 1 = 2` bản cho 3 người (ít hơn `3` bản của song song 1-1).
- **Chứng minh phát hiện cùng mạng theo IP công khai (`sameNetwork`):**
  - *Tạo kịch bản:* chạy `--route auto` với 2 máy nhận: 1 máy bắt chung **Wi-Fi lớp** với máy gửi, 1 máy bắt **4G**.
  - *Chứng minh:* TUI máy gửi đã in sẵn IP công khai của từng người nhận (`[2] r1 (<IP>) sẵn sàng`); muốn in thêm IP công khai của chính máy gửi cạnh IP người nhận, chèn 1 dòng ngay trước `sameNetwork(...)` ở [`src/multisend/join.go:247`](../../src/multisend/join.go#L247):
    ```go
    fmt.Println("IP check: sender=", s.opts.publicHost, "receiver=", e.host, "sameNet=", sameNetwork(s.opts.publicHost, e.host))
    ```
    *(Hoặc không cần sửa code: gõ `curl -s ifconfig.me` trên từng máy để đối chiếu nhanh.)*
- **Chứng minh chuyển đường động `hub ↔ croc 1-1`:**
  - *Tạo kịch bản dễ nhất tại lớp:*
    - **Tự tách LAN (D26):** dùng đúng kịch bản `1 + m` ở trên (máy gửi + 1 người nhận chung Wi-Fi lớp, 1 người nhận dùng 4G, chạy `--route auto`) → thấy TUI tự phân 1 người đi `1-1/lan`, 1 người đi `hub`.
    - **Chuyển giữa chừng `hub → 1-1` (D23):** máy gửi dùng mạng khỏe (ví dụ 5G), người nhận dùng mạng khác IP với máy gửi, file **≥ 130 MiB** để đủ thời gian > 30 s.
  - *Chứng minh:* TUI tự in `nhận qua croc 1-1 (cùng mạng)` hoặc `chuyển sang croc 1-1 ở X%` kèm nhãn `1-1/lan` / `1-1/direct` (nhãn này chỉ xuất hiện khi tiến trình con `croc` thật sự ghi `status.json`). Muốn rõ hơn lúc kéo về hub thì thêm 1 dòng trong `moveBack`: `fmt.Println("route switch -> hub, member:", sl.member, "reason:", reason)`.
- **Chứng minh `--route direct` không dùng đệm & `--max-direct` xếp hàng FIFO:**
  - *Tạo kịch bản:* chạy `croc send --receivers 3 --route direct --max-direct 2 <file>` với 3 máy nhận (hoặc tạo file rỗng lớn hơn ổ đĩa relay: `truncate -s 4200M big.bin`).
  - *Chứng minh:* log relay hiện `(max 3 receivers, 0 bytes)`, TUI hiện `uploaded=0 ratio=0.000`, và 2 người chạy `1-1` trước trong khi người thứ 3 đứng `chờ bắt đầu` cho tới khi 1 người xong. Có thể thêm 1 dòng ở `enqueueOrMoveDirect`: `fmt.Println("direct active:", s.activeDirect(), "waiting:", len(s.directQueue))`.

---

### Nguyen: Người nhận, Resume hai đường & Giao diện Terminal / Log

**Phạm vi đọc code:** [`src/multirecv/`](../../src/multirecv/) (`client.go`, `receive.go`, `resume.go`, `stream.go`, `direct.go`), [`src/cli/multi_ui.go`](../../src/cli/multi_ui.go), [`src/cli/multi.go`](../../src/cli/multi.go).

1. **Khởi chạy & kiểm tra đường dẫn (`client.go`, `receive.go`):**
   - `receiveMulti` gọi `multirecv.Receive`: nếu chưa thấy người gửi (`no-sender`), tự thử lại mỗi 5 giây trong 30 giây → chạy `JoinSession` lấy `dataKey`, danh sách file và `doneToken`.
   - Kiểm tra an toàn đường dẫn qua `src/receivefs` (chặn `../`, đường dẫn tuyệt đối, tên thiết bị Windows).
2. **File dở chung định dạng & tệp Sidecar (`resume.go`, `receive.go`):**
   - **File dở giống hệt `croc` 1-1:** cấp sẵn kích thước file đích, các khối 32 KB chưa nhận là toàn byte 0; lúc nối lại dùng `utils.MissingChunks` tìm lỗ hổng đầu tiên (`firstGap`, làm tròn xuống bội 32 KB). Vì cả đường hub lẫn croc 1-1 đều ghi byte rõ chưa nén xuống cùng định dạng này, đổi đường qua lại không bao giờ lệch chỉ số.
   - **Tệp Sidecar** lưu tại `--out/.croc-multi-<manifestID[:16]>.json` (ghi nguyên tử qua file tạm rồi rename, tự xóa sau khi gửi `done`):
     ```json
     {"rid": "<32 hex>", "manifest": "<64 hex sha256>", "files": [{"path": "...", "size": 123, "verified": false}]}
     ```
     - `rid`: mã 16 byte cố định của máy nhận để nối lại lấy đúng slot cũ.
     - `manifestID = sha256(danh sách (path, size) đã sắp xếp)`: tìm file theo 16 ký tự đầu rồi đối chiếu đủ 64 ký tự bên trong. Nhờ chỉ băm `(path, size)` (không phụ thuộc `dataKey` hay mã 3 từ), **dù người gửi khởi động lại với mã mới hay đổi phòng**, máy nhận vẫn nối tiếp được; còn file trùng tên không có trong sidecar thì từ chối (`destination already exists`) để không ghi đè nhầm.
     - `verified`: đánh dấu trên máy nhận sau khi khớp SHA-256 ở `file-end` (hub) hoặc khi croc 1-1 thoát mã 0 (`markVerified`). Giúp (1) không tải lại file đã xác thực dù chứa khối toàn byte 0, và (2) file đã ghi đủ byte nhưng sập trước khi kiểm băm vẫn kiểm lại SHA-256 ở lần chạy sau.
     - *(Lưu ý nhỏ khi phản biện: nếu gửi thư mục nhiều file qua 1-1 rồi bị kéo về hub giữa chừng, vì hub dùng 1 con trỏ tuần tự `START(k)`, hub sẽ bắt đầu từ `file-end` của file chưa `verified` đầu tiên và phát lại các file đứng sau nó.)*
3. **Vòng lặp nhận & đổi đường (`stream.go`, `direct.go`):**
   - `receiveStream` vừa nhận `DATA` (giải mã AES-GCM, ghi vào `offset`, kiểm SHA-256 ở `file-end`, gặp `all-end` thì gửi `done{ok:true, token}`), vừa lắng nghe `controlCh`:
     - Gặp `ControlDirect{secret}` → đóng hub `Receiver` (giữ file dở + lưu sidecar), chạy `startDirect` gọi `multidirect.Receive` (tự thử lại tối đa 3 lần, cách 2 giây). Thoát mã 0 → `markVerified` → gửi `done{token}` → xóa sidecar.
     - Gặp `ControlHub` (hoặc 1-1 lỗi cả 3 lần) → hủy child, quét lại file dở bằng `utils.MissingChunks`, gửi `ready{rid, resume}` (kèm `reason: "direct-failed"` nếu 1-1 lỗi) để nhận tiếp từ hub.
     - Gặp `sender-gone` / mất mạng / Ctrl+C → hủy child, giữ file dở + sidecar, in hướng dẫn chạy lại để nhận tiếp.
4. **Giao diện Terminal (`sendUI` trong `src/cli/multi_ui.go`) & nơi xuất log:**
   - **Toàn bộ log tiến độ, sự kiện, tóm tắt và dòng `bench:` đều in ra `stderr`** (lưu log bằng `2> send.log`).
   - **Dòng tiến độ trực tiếp:** `startTicker` vẽ lại mỗi **500 ms** bằng `\r` trên terminal thật, hoặc in dòng thường mỗi **5 giây** khi redirect ra file. Tốc độ tính bằng `sample()` trên cửa sổ trượt **3 giây** (`speedWindow`).
   - **`--approve`:** `pause()` tạm dừng vẽ tiến độ và giữ sự kiện mới trong `deferredLines`, `resume()` xả ra sau khi người dùng trả lời `[y/N]`.
   - **Tổng kết & `bench:` cuối phiên (`finish`, dòng 418–446):**
     - `Tóm tắt: <done>/<want> xong. Tải lên <uploaded> (<ratio>x) trong <secs> s (<mbps> Mbit/s); chậm nhất [<id>]`
     - `bench: role=send-peer id=... name=... route=hub|1-1 path=-|lan|direct|derp|relay bytes=... seconds=... mbps=... result=done|failed|left`
     - `bench: role=send n=... done=... bytes=... uploaded=... ratio=... seconds=... mbps=...`
   - Phía nhận in trạng thái đổi đường, tiến độ file, đường dẫn lưu và:
     - `bench: role=recv name=... route=... path=... bytes=... resumed=... seconds=... mbps=... result=done|failed`

#### Ví dụ cách chứng minh nhanh (cố tự nghĩ thêm trường hợp để chuẩn bị trc)
- **Chứng minh Resume (không tải lại từ đầu & tự dọn sidecar file):**
  - *Tạo kịch bản:* gửi 1 file ~100 MiB qua `--route hub` (hoặc máy nhận dùng 4G cho đủ thời gian ngắt); thấy máy nhận chạy tới khoảng 30–50% thì bấm **Ctrl+C**, rồi chạy lại đúng lệnh nhận đó vào cùng `--out`.
  - *Chứng minh:* ngay sau Ctrl+C, gõ `ls -la <thư mục nhận>` thấy file đích + tệp `.croc-multi-*.json`. Lần chạy lại, dòng cuối in `bench: role=recv ... bytes=<phần mới> resumed=<phần giữ từ trước> ... result=done` (`resumed > 0`), kiểm `sha256sum` khớp file gốc, gõ lại `ls -la` thấy `.croc-multi-*.json` đã tự xóa.
  - *Log tạm cực gọn:* chèn 1 dòng trong `partialGap` ([`src/multirecv/resume.go:107`](../../src/multirecv/resume.go#L107)) và ở [`src/multisend/join.go:253`](../../src/multisend/join.go#L253) trước `TypeStart`:
    ```go
    fmt.Println("resume file:", rel, "from byte:", gap)
    // và ở sender:
    fmt.Println("hub START member:", e.id, "from record:", k)
    ```
- **Chứng minh không ghi đè file có sẵn:**
  - *Tạo kịch bản:* gõ `touch <thư mục nhận>/test.txt` (không có sidecar) rồi gửi 1 file `test.txt` vào thư mục đó.
  - *Chứng minh:* máy nhận báo ngay `destination already exists` và dừng, không đụng vào file cũ.

---

## Phần 3. Kịch bản chứng minh cải tiến trực tiếp tại lớp (cùng phòng học, chỉ cần đổi Wi-Fi / 4G)

Phần này dùng để **demo nhanh, dễ tái tạo ngay tại lớp** với 1 máy gửi + 2–3 máy nhận và relay Azure public đang chạy (`4.194.10.64:9009`) — **không cần cài hay nhớ lệnh bóp mạng phức tạp**, chỉ cần đổi **Wi-Fi lớp ↔ 4G/5G** và dùng biến đếm `copiesSent` ở mục của Long.

> **Mẹo set up nhanh trong lớp:**
> - Muốn 2 máy **đi LAN** → cho cả hai bắt chung **Wi-Fi lớp** (cùng IP công khai).
> - Muốn 2 máy **đi qua Internet / relay Azure** → cho 1 bên (thường là máy gửi hoặc máy nhận) chuyển sang **4G/5G riêng** để khác IP công khai.

### `croc` 1-1 bình thường (không dùng `multi`)
Trước khi so với `multi-send`, có thể đo nhanh thời gian gửi bằng `croc` 1-1 gốc (không truyền `--receivers` hay `--multi`, dùng relay công cộng mặc định của `croc` hoặc thêm `--relay 4.194.10.64:9009` nếu muốn đi cùng relay Azure):
```bash
# Máy gửi (thêm time ở đầu để bấm giờ; gửi cho N người thì chạy N lần hoặc mở N tab song song):
time croc send <file>

# Máy nhận (nhập mã 3 từ máy gửi vừa in ra):
croc --out <thư mục nhận>
```
Dùng tổng thời gian từ lúc bắt đầu gửi tới khi người nhận cuối xong làm mốc so sánh trực tiếp với `--route hub` và `--route auto` ở các case bên dưới.

### Case 1 — Người gửi là điểm nghẽn ($x$ nhỏ — Case A trong bench)
- **Tạo kịch bản:** Máy gửi chuyển sang **4G** (upload yếu, khác IP với lớp); 2–3 máy nhận dùng **Wi-Fi lớp**. Chọn file ~50 MiB.
- **Chạy so sánh:** gửi lần lượt với `--route direct` (song song 1-1) → `--route hub` → `--route auto`.
- **Chứng minh thấy ngay:**
  - `--route direct`: log in `copies sent: 1, 2, ..., N` (phát N bản qua 4G yếu) → **chậm nhất**.
  - `--route hub` và `--route auto`: `auto` tự thấy $x$ yếu nên **giữ mọi người ở hub**, log chỉ in đúng **`copies sent: 1 (-> hub)`**, TUI hiện `ratio ≈ 1.001` → **nhanh hơn hẳn song song 1-1**.

### Case 2 — Nhóm hỗn hợp LAN + Internet (chứng minh edge case `1 + m` bản của `auto`)
- **Tạo kịch bản:** **Máy gửi + 1 máy nhận dùng Wi-Fi lớp** (cùng LAN), **2 máy nhận còn lại dùng 4G** (đi qua Azure relay). Chọn file ~50–100 MiB.
- **Chạy so sánh:** `--route direct` → `--route hub` → `--route auto`.
- **Chứng minh thấy ngay:**
  - `--route direct`: máy gửi phát **3 bản** (`copies sent: 1..3`).
  - `--route hub`: mọi người (kể cả máy ngồi ngay cạnh cùng Wi-Fi) đều phải đi vòng ra Azure relay (`copies sent: 1`).
  - `--route auto`: máy cùng Wi-Fi tự tách sang **`1-1/lan`** (cực nhanh, không tốn Internet), 2 máy 4G dùng chung **1 bản trên hub** → log in đúng **`copies sent: 2`** (`1 + 1 < 3`), tổng thời gian nhanh hơn cả hai cách còn lại.

### Case 3 — Người nhận là điểm nghẽn hoặc rớt mạng giữa chừng (Case D & Resume)
- **Tạo kịch bản:** Máy gửi dùng Wi-Fi/5G; 2 máy nhận ngồi **Wi-Fi lớp** (nhanh), máy nhận thứ 3 dùng **4G yếu** (hoặc chủ động bấm **Ctrl+C** ở ~40% rồi chạy lại đúng lệnh nhận). Chạy `--route hub` hoặc `--route auto`.
- **Chứng minh thấy ngay:**
  - Trên TUI: **2 máy nhanh xong trước**, không bị kéo chậm theo máy yếu (nhờ bộ đệm đĩa `multispool` đọc độc lập).
  - Máy bấm Ctrl+C: gõ `ls -la <thư mục nhận>` thấy file dở + `.croc-multi-*.json`; chạy lại lệnh nhận thì in `bench: role=recv ... resumed=<bytes> ... result=done`, khớp `sha256sum`.

### Case 4 — Relay là điểm nghẽn ($y$ nhỏ — Case B)
- **Tạo kịch bản:** Máy gửi dùng **5G khỏe**, 2–3 máy nhận dùng **Wi-Fi lớp** (khác IP với máy gửi), chọn file **≥ 130 MiB** (để đủ > 30 s cho `pickMove` và bật Tailcat).
- **Chứng minh thấy ngay:** Chạy `--route hub` vs `--route auto`: nếu đường ra của Azure relay chậm hơn đường 5G của máy gửi, sau ~10 s `auto` sẽ tự in **`chuyển sang croc 1-1 ở X% (1-1 dự kiến nhanh hơn hub)`** và hoàn thành nhanh hơn `--route hub`.
- *(Ghi chú: vì Azure VM thực tế có thể rất nhanh > 200 Mbit/s nên nếu tự nhiên relay không bị nghẽn, trường hợp này có thể giải thích bằng số liệu đã đo sẵn trong `docs/bench.md` & `docs/danh-doi.md` thay vì cố bóp mạng bằng `tc` lúc đang demo.)*

### Case 5 — File lớn hơn ổ đĩa relay (`--route direct` + `--max-direct`)
- **Tạo kịch bản:** Tạo nhanh file rỗng 4.2 GiB trong 0.01 giây: `truncate -s 4200M big.bin`.
- **Chứng minh thấy ngay:**
  - Chạy `croc send --receivers 3 --route hub big.bin` → bị từ chối ngay (`file larger than this relay's buffer`).
  - Đổi sang `croc send --receivers 3 --route direct --max-direct 2 big.bin` → mở phòng thành công ngay (log relay hiện `0 bytes`, TUI hiện `uploaded=0`), 2 người đầu chạy `1-1` trước còn người thứ 3 xếp hàng `chờ bắt đầu`.

