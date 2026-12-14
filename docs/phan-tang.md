# croc và multi-send hoạt động thế nào qua từng tầng

Tài liệu này giải thích, bằng ngôn ngữ thường, **croc 1-1** làm gì ở từng tầng
mạng để gửi một file từ máy này sang máy kia an toàn và nhanh, đồng thời chỉ rõ
**chế độ `multi-send` (`--receivers N`)** đã **dùng lại**, **thay đổi**, hay
**thêm mới** những gì ở đúng từng tầng đó. Người đọc không cần biết trước các kỹ
thuật bên dưới — mỗi thuật ngữ đều được giải thích khi xuất hiện.

> **Ghi chú về độ chính xác.** Bảng tóm tắt ban đầu của croc 1-1 có vài chi tiết
> khác với mã nguồn hiện tại; các chỗ đó được sửa ngay trong bài và gom lại ở
> mục [Những điểm cần lưu ý](#những-điểm-cần-lưu-ý). Phần `multi-send` phản ánh
> đúng mã nguồn hiện tại (`src/multi*`, `src/tcp/multi_room.go`, `src/cli/multi*.go`,
> `tools/multi-ui`).

---

## Bức tranh tổng thể

### 1. croc 1-1 (một gửi – một nhận)

Khác với FTP hay HTTP upload/download (một bên là server giữ file, bên kia là
client), croc kết hợp hai mô hình:

- **Client–Server cho pha "làm quen" (signaling).** Hai máy chưa biết địa chỉ
  của nhau, nên cả hai cùng kết nối tới một máy chủ trung gian gọi là **relay**.
  Relay chỉ đóng vai "bàn lễ tân": ghép hai người dùng cùng một mã lại với nhau.
- **P2P cho pha truyền dữ liệu.** Khi đã quen nhau, hai máy cố nói chuyện
  **trực tiếp**. Chỉ khi không đi thẳng được thì dữ liệu mới đi vòng qua relay.

Dù đi đường nào, relay (hoặc bất kỳ ai nghe lén trên đường) cũng **không đọc
được nội dung file**, vì dữ liệu đã được mã hóa từ đầu đến cuối.

```
 Người gửi ──(1) cùng mã "3 từ"──► Relay ◄── Người nhận
     │                                          │
     └────────(2) đi thẳng nếu được─────────────┘
              (hoặc vòng qua relay nếu không)
```

### 2. multi-send (một gửi – nhiều nhận)

Nếu gửi một file cho N người bằng cách mở N phiên croc 1-1 song song, băng thông
tải lên của người gửi bị chia N. Ngược lại, nếu đẩy tất cả qua một máy chủ trung
gian, người gửi chỉ tải lên **một lần**, nhưng khi đường ra của relay bị nghẽn
hoặc người nhận ở cùng mạng LAN với người gửi thì đi qua relay lại chậm hơn
croc 1-1.

`multi-send` kết hợp cả hai theo mô hình **lai (hybrid)**:

- **Hub có đệm đĩa làm mặt phẳng điều khiển và đường mặc định (`src/multihub`,
  `src/multispool`).** Người gửi tải lên **một bản mã hóa duy nhất** vào bộ đệm
  đĩa trên relay nhóm (không có phòng chờ). Mỗi người nhận tự đọc từ bộ đệm ở
  tốc độ riêng của mình; vào muộn hay rớt mạng đều nhận tiếp được.
- **Tự động tách sang croc 1-1 khi có lợi (`--route auto`, `src/multidirect`).**
  Trong lúc truyền, hub báo tốc độ thực tế về cho người gửi. Nếu tách một người
  nhận sang phiên **croc 1-1** riêng (đi LAN, đục lỗ NAT trực tiếp, hoặc mượn
  thêm relay công cộng của croc) nhanh hơn hub, người gửi sẽ chuyển người đó
  sang 1-1 để tận dụng **cả** băng thông tải lên của mình lẫn đường ra của relay.
- **Kết nối hub luôn là "bàn điều khiển" (control plane).** Dù dữ liệu đang đi
  qua hub hay đi 1-1, việc duyệt người nhận, lệnh chuyển đường, báo hoàn thành
  hay dừng phiên khi người gửi thoát đều đi qua hub.
- Ngoài CLI (`croc send --receivers N` / `croc --multi CODE`), nhóm còn bọc thêm
  giao diện web cục bộ tại `tools/multi-ui` (chỉ mở ở `127.0.0.1`) để gửi/nhận
  mà không cần gõ lệnh.

```
                     ┌──► Người nhận A (đọc từ đệm đĩa ở tốc độ riêng)
 Người gửi ──(1 bản)─┼──► Relay Hub + Đệm đĩa ──► Người nhận B (vào muộn / resume)
     │               └──► (luôn giữ kênh điều khiển cho mọi người nhận)
     │
     └──(tách sang croc 1-1 khi nhanh hơn: LAN / Tailcat / relay công cộng)──► Người nhận C
```

---

## Tầng Ứng dụng: bảo mật, chia nhỏ và điều phối dữ liệu

Đây là tầng "nội dung": chương trình làm gì với chính dữ liệu, khóa mã hóa và
trạng thái file của bạn.

### 1. PAKE: biến mật khẩu ngắn thành khóa mạnh

- **croc 1-1:** Khi gửi file, croc cho bạn một mã như `1234-tao-cam-xe`. Mã này
  rất ngắn so với khóa mã hóa thật (256 bit). **PAKE** (Password-Authenticated
  Key Exchange — trao đổi khóa có xác thực bằng mật khẩu) cho phép hai bên trao
  đổi vài thông điệp toán học để **cùng ra một khóa dài, ngẫu nhiên, dùng một
  lần** — chỉ khi nhập đúng cùng một mã. Người nghe lén không suy ra được khóa,
  và mỗi phiên chỉ được đoán sai một lần. croc dùng SPAKE2 trên đường cong
  elliptic (mặc định `p256`, đổi được bằng `--curve`).
- **Với `multi-send`:**
  - **Dùng lại:** giữ nguyên hai gói `src/pakekey` và `src/codephrase` của croc,
    không sửa thuật toán bên trong.
  - **Thay đổi (mô hình 2 tầng khóa):** một phiên có nhiều người nhận nên không
    dùng thẳng khóa PAKE để mã hóa file (nếu không, người gửi sẽ phải mã hóa
    file N lần). Thay vào đó:
    1. Người gửi chạy PAKE **riêng với từng người nhận** (gắn mã phòng
       `"multi:" + RoomName + "/" + memberID` để người này không dùng lại thông
       điệp của người kia) → sinh ra **khóa cặp (`pairKey`)** riêng cho từng
       người. `pairKey` chỉ đóng vai trò đường hầm bắt tay để trao `session` an
       toàn qua relay mà không cho kẻ nghe lén thử đoán mã offline.
    2. Người gửi sinh **một `dataKey` ngẫu nhiên 32 byte chung cho cả phiên**,
       bọc nó trong thông điệp `session` (cùng danh sách file và thẻ xác nhận
       riêng `doneToken`) rồi mã hóa bằng `pairKey` gửi riêng cho từng người
       nhận hợp lệ. Nhờ tách hai tầng khóa, file chỉ cần mã hóa **một lần**
       bằng `dataKey`.
  - **Thêm mới (duyệt người nhận và chống làm phiền ở phía người gửi):** vì
    nhiều người có thể đứng chung sau một IP NAT (lớp học, văn phòng), hub không
    khóa theo IP. Thay vào đó phía người gửi (`src/multisend`) tự đặt hạn **10
    giây** cho PAKE (để kết nối lỗi hoặc cố tình treo không chiếm giữ chỗ của
    hub), bộ giới hạn đoán sai mã (tối đa 10 lần liên tiếp, hồi 1
    lượt mỗi 30 giây), tùy chọn `--approve` để hỏi duyệt tay từng người sau khi
    PAKE xong, và lệnh `KICK` để buộc hub cắt kết nối ngay khi bị từ chối hoặc
    khi đã đủ `--receivers N` chỗ.

### 2. Mã hóa dữ liệu và kiểm tra toàn vẹn

- **croc 1-1:** Mọi khối dữ liệu được mã hóa bằng **AES-256-GCM**. Chữ "GCM"
  nghĩa là ngoài việc che nội dung, nó còn kèm một "con dấu" để phát hiện nếu dữ
  liệu bị sửa trên đường đi — sai một bit là khối đó bị từ chối.
- **Với `multi-send`:**
  - **Dùng lại:** vẫn dùng **AES-256-GCM** qua `src/crypt` (`NewAESGCM`,
    `EncryptAEADTo`), mỗi bản ghi có nonce 12 byte ngẫu nhiên riêng.
  - **Thay đổi / thêm mới:**
    - Dữ liệu được mã hóa **một lần duy nhất** bằng `dataKey` rồi đẩy lên hub;
      hub chỉ chuyển tiếp bản mã và hoàn toàn không đọc được nội dung.
    - Bên trong lớp mã hóa là các **bản ghi có cấu trúc** (`src/multiwire`):
      `chunk` (mang `fileIdx` và `offset`), `file-end` (mang băm **SHA-256** của
      file), và `all-end`. Nhờ đặt vị trí và mã băm **bên trong** bản mã, hub
      không thể tráo vị trí hay làm rơi khối mà không bị phát hiện.
    - Người gửi tính **SHA-256** ngay trong lúc đọc file (`io.TeeReader`), không
      cần đọc trước toàn bộ file để băm.
    - **`doneToken` (`HMAC-SHA256` từ `dataKey` và `memberID`):** cấp riêng cho
      từng người trong `session` đã mã hóa; khi tải xong, người nhận phải trả
      đúng thẻ này trong `done` để hub không thể giả mạo báo "đã xong".

### 3. Chia nhỏ (chunking), nén và đánh số bản ghi

- **croc 1-1:** File được cắt thành nhiều **khối nhỏ** (khoảng 32 KB mỗi khối)
  để gửi song song, mã hóa độc lập và nối lại khi đứt. Trước khi mã hóa, khối có
  thể được **nén** để tiết kiệm băng thông (với file đã nén sẵn như `.zip`,
  `.mp4` thì gần như không lợi, croc vẫn xử lý bình thường).
- **Với `multi-send`:**
  - **Dùng lại:** giữ nguyên kích thước khối **32 KB** (`models.TCP_BUFFER_SIZE / 2`).
  - **Thay đổi:**
    - **Không nén trên đường hub** (`src/multisend/sender.go` đọc thẳng khối dữ
      liệu vào bản ghi rồi mã hóa) để luồng đơn giản và nhanh. Khi một người nhận
      được chuyển sang đường croc 1-1, tiến trình con croc vẫn dùng hành vi nén
      mặc định của croc 1-1.
    - **Đánh số bản ghi xác định (`multiwire.RecordIndex`):** người gửi đọc bằng
      `io.ReadFull` nên mọi khối (trừ khối cuối file) luôn dài **đúng 32 KB**
      (không bị đọc hụt giữa chừng). Vì hub chỉ lưu các bản ghi đã mã hóa
      (`0, 1, 2, ...`) và không thể đọc `offset` bên trong bản mã, kích thước cố
      định 32 KB giúp `RecordIndex` tính thẳng số thứ tự bản ghi `k` từ
      `(fileIdx, offset)` để người gửi báo `START(memberID, k)` khi nối lại.

### 4. Đệm đĩa trên relay (`src/multispool`) — chỉ có ở `multi-send`

- **croc 1-1:** Relay không lưu file lên đĩa; nó chỉ nối ống trực tiếp giữa hai
  máy.
- **Với `multi-send` (thêm mới hoàn toàn):**
  - Ban đầu hub giữ hàng đợi 8 MB trên RAM cho mỗi người nhận, khiến cả phòng bị
    kéo chậm theo người chậm nhất và không thể nhận lại nếu rớt mạng.
  - Bản hiện tại thêm **bộ đệm đĩa (`src/multispool`)** trên relay: ngay khi mở
    phòng (không còn phòng chờ), người gửi tải bản mã vào một file `*.spool`
    trên đĩa relay. Mỗi người nhận đọc từ file đệm theo tốc độ riêng của mình;
    người vào muộn hay rớt mạng đều đọc tiếp từ bản ghi `k` tương ứng.
  - File đệm bị **xóa ngay khi người gửi thoát** (trước khi gửi `sender-gone`),
    và relay kiểm soát dung lượng bằng `--multi-spool-max-gb`,
    `--multi-room-max-gb`, `--multi-spool-min-free-mb` (mượn ý tưởng giới hạn
    dung lượng, `src/diskusage` và dọn file tồn khi khởi động từ `src/store`,
    nhưng viết nhẹ riêng cho luồng tuần tự thay vì dùng `store.Service`).

### 5. Resume (tiếp tục khi bị gián đoạn)

- **croc 1-1:** Máy nhận ghi nhớ những khối đã có (tạo file đích đúng kích
  thước, các khối chưa nhận là toàn byte 0, quét bằng `utils.MissingChunks`).
  Nếu mạng rớt rồi chạy lại, hai bên chỉ truyền phần còn thiếu và kiểm tra băm.
- **Với `multi-send`:**
  - **Dùng lại:** áp dụng **chính định dạng file dở của croc 1-1** (cấp sẵn đủ
    kích thước, quét lỗ hổng bằng `utils.MissingChunks`) và bộ chuẩn hóa đường
    dẫn an toàn `src/receivefs`. Nhờ dùng chung định dạng, một người nhận có thể
    tải nửa đầu qua **hub** rồi tải nửa sau qua **croc 1-1** (hoặc bị rút từ 1-1
    ngược về hub) mà không mất một byte nào.
  - **Thêm mới (tệp trạng thái sidecar — `src/multirecv/resume.go`):** mỗi lần
    nhận tạo tệp `.croc-multi-<manifestID>.json` trong thư mục đích, lưu:
    - `receiverID` ngẫu nhiên 16 byte cố định qua các lần chạy lại, giúp người
      gửi trả lại **đúng slot cũ** thay vì tốn thêm một chỗ trong `--receivers N`.
    - `manifestID = sha256(danh sách path + size)`: thay vì gắn tệp trạng thái
      với `dataKey` hay mã 3 từ (vốn đổi mới mỗi phiên), việc băm theo danh
      sách file giúp người nhận vẫn nhận ra các file dở để nối lại ngay cả khi
      người gửi phải khởi động lại với `dataKey` mới.
    - Danh sách file đã kiểm băm xong (`verified`): do **máy nhận** tự kiểm tra
      (khớp SHA-256 ở `file-end` trên đường hub, hoặc croc 1-1 thoát mã 0) và
      lưu ngay trong tệp sidecar cục bộ (xóa tệp sidecar khi hoàn tất toàn bộ).
      Cờ này giúp tránh tải lại file đã xác thực dù bên trong có khối toàn byte
      0, đồng thời đảm bảo file đã ghi đủ byte nhưng chưa kịp kiểm băm trước khi
      sập vẫn được kiểm tra SHA-256 ở lần chạy lại.

---

## Tầng Giao vận: tìm nhau, ghép kênh và dùng hết băng thông

Tầng này lo chuyện "đưa các khối đi bằng đường ống TCP/UDP nào".

### 1. Bắt tay relay và phân nhánh phòng `multi:`

- **croc 1-1:** Hai bên nối tới cổng TCP mặc định **9009** của relay qua
  `tcp.ConnectToTCPServerControlContext`, dùng khung `src/comm` (`"croc"` | độ
  dài u32 | nội dung, tối đa 64 KB), rồi relay ghép cặp 2 máy vào cùng phòng.
- **Với `multi-send`:**
  - **Dùng lại:** giữ nguyên bắt tay client–relay, mật khẩu relay, cổng TCP
    **9009**, và khung `src/comm` tối đa 64 KB.
  - **Thay đổi (`src/tcp/multi_room.go`):** đặt tiền tố **`multi:`** trước tên
    phòng (`"multi:" + RoomName`). Relay thấy tiền tố này thì chuyển kết nối
    sang `multihub` thay vì ghép cặp 1-1, và dùng bộ giới hạn lượt vào riêng
    (**120 lượt/phút** theo IP và theo phòng, `--multi-join-rate`) để nhiều máy
    chung một NAT không bị chặn nhầm. Nếu nối nhầm vào relay croc cũ không hiểu
    `multi:`, client phát hiện sau 5 giây chờ `JOIN_ACK` và báo lỗi rõ ràng.

### 2. UDP multicast trong LAN & nhiều kết nối TCP song song

- **croc 1-1:**
  - **Tìm nhau trong LAN bằng UDP multicast (`239.255.255.250`):** máy nhận
    "hét" lên mạng nội bộ hỏi có ai gửi mã này không; nếu cùng mạng thì nối
    thẳng không qua Internet.
  - **Nhiều kết nối TCP song song:** thay vì một kết nối TCP đơn lẻ khó kéo hết
    băng thông khi độ trễ cao, croc mở **nhiều kết nối song song** trên các cổng
    dữ liệu của relay (mặc định 5 cổng `9009–9013`, tối đa 8) và chia khối cho
    chúng cùng gửi.
- **Với `multi-send`:**
  - **Thay đổi lớn trên đường hub (1 kết nối TCP ghép kênh):** đường hub
    **không** mở 5–8 cổng TCP song song và **không** tự phát UDP multicast. Mỗi
    client chỉ giữ **một kết nối TCP duy nhất** tới cổng 9009 của relay, và
    chạy giao thức khung `src/multiwire` (`type u8 | flags u8 | from u16 | to
    u16 | payload`) để ghép chung cả **điều khiển** (`JOIN`, `JOIN_ACK`,
    `MEMBER_JOINED/LEFT`, `DIRECT`, `PING`, `ERROR`, `KICK`, `START`, `STOP`,
    `STATS`) lẫn **dữ liệu** (`DATA`) trên cùng đường ống đó.
    - Mỗi người nhận có một goroutine ghi riêng ưu tiên gửi khung điều khiển
      trước khung `DATA`.
    - Hub gửi `PING` mỗi 15 giây (60 giây im lặng thì ngắt) và áp dụng
      `--multi-stall-timeout` (30 giây tắc gửi thì loại riêng người nhận bị kẹt
      mà không làm chậm người khác).
  - **Dùng lại nguyên vẹn trên đường 1-1 (`src/multidirect`):** khi chuyển một
    người nhận sang croc 1-1, hai bên gọi chính file thực thi `croc` hiện tại
    dưới dạng **tiến trình con** (`croc send` / `croc receive`, với mã bí mật
    truyền qua biến môi trường `CROC_SECRET` và `--exclude-file` khớp chính xác
    manifest). Chọn tiến trình con thay vì gọi thư viện để cách ly hoàn toàn các
    trạng thái toàn cục của croc (như tùy chọn `Quiet` chiếm `os.Stderr`). Nhờ
    vậy, đường 1-1 **thừa hưởng trọn vẹn** UDP multicast LAN và nhiều kết nối
    TCP song song của croc 1-1, đồng thời báo đường truyền và số byte đã gửi về
    cho tiến trình cha qua tệp trạng thái (`CROC_MULTI_STATUS_FILE`).

---

## Tầng Mạng & Liên kết: vượt qua router và chọn đường động

Đây là phần xử lý NAT (router chặn kết nối gọi vào từ Internet), tìm đường đi
nhanh nhất và dự phòng khi không nối thẳng được.

### 1. NAT, STUN, đục lỗ và DERP trong croc 1-1

- **Vấn đề NAT:** Router cho phép máy bên trong gọi ra ngoài, nhưng chặn người
  lạ gọi vào. Nếu cả hai bên đều sau NAT thì không ai tự gọi được cho ai.
- **STUN và đục lỗ NAT:** Mỗi máy hỏi một máy chủ ngoài để biết địa chỉ công
  khai của mình (STUN), rồi hai bên cùng lúc gửi gói về phía nhau để mở "lỗ"
  trên router. Với một số loại NAT khắt khe (như symmetric NAT ở mạng di động
  hoặc công ty), đục lỗ thất bại và phải đi vòng qua relay.
- **Cách croc làm trong code:** croc **không tự viết STUN hay đục lỗ** — phần
  này được giao cho thư viện **Tailcat** (dựa trên công nghệ Tailscale/WireGuard
  chạy ngay trong tiến trình, không cần cài VPN). Ở chế độ mặc định
  (`--transport auto`), sau PAKE hai bản croc native sẽ:
  1. Bắt đầu kết nối qua máy chủ trung chuyển **DERP** (chỉ cần gọi ra ngoài nên
     gần như luôn thông ngay, không phải chờ đục lỗ xong mới gửi),
  2. Âm thầm thử **đục lỗ nâng cấp lên đường trực tiếp** trong lúc dữ liệu vẫn
     đang chạy (nếu thành công thì chuyển ngầm không gián đoạn).
  Nếu đối phương là bản cũ/trình duyệt hoặc Tailcat không kịp thiết lập, croc
  quay về truyền qua các cổng relay.

#### Hai kiểu "race" bạn có thể thấy trong log của croc 1-1

1. **Chọn relay công cộng (`src/publicrelay`):** nếu không chỉ định relay, croc
   ping đồng thời `1.getcroc.com` … `4.getcroc.com` và **dùng relay trả lời đầu
   tiên**, hủy các lần thử còn lại.
2. **Tailcat so với relay:** Tailcat có thời hạn thiết lập; quá hạn thì hai bên
   dùng relay dự phòng. (Còn việc mở 5–8 cổng dữ liệu trên **một** relay là chia
   việc song song, không phải đua nhau.)

### 2. Với `multi-send`: đường hub, chọn đường động và các bản vá Tailcat

- **Đường hub (mặc định khi mới vào):** mọi máy chỉ cần mở kết nối TCP gọi ra
  ngoài tới relay nhóm, nên đi qua mọi loại NAT/tường lửa ngay lập tức mà không
  cần STUN hay đục lỗ.
- **Đường 1-1 dùng relay công cộng của croc (thay vì relay nhóm):** khi tách một
  người nhận sang croc 1-1, tiến trình con **không** đi qua relay nhóm (vì sẽ
  tranh giành cùng băng thông ra của hub và tốn thêm upload của người gửi), mà
  dùng mặc định `--transport auto` với **relay công cộng của croc**: tự thử
  **LAN → Tailcat (DERP rồi nâng cấp trực tiếp) → relay công cộng**.
- **Sửa lỗi & tinh chỉnh Tailcat trong repo (`internal/tailcat`, `src/croc`):**
  - Vá lỗi gói chào "meow" trên DERP bị rớt khi người nhận nối DERP trước người
    gửi (backport từ Tailscale: gửi lại mỗi giây cho tới khi thông).
  - Tăng độ trễ trước khi relay bắt đầu đua (`stagedRelayDelay`) từ **350 ms lên
    1 giây**, giúp Tailcat kịp dựng đường trực tiếp thay vì bị relay gần giành
    mất.
- **Tự động phát hiện cùng mạng và cân bằng tải (`src/multisend/route.go`) —
  thêm mới hoàn toàn:**
  1. **Cùng mạng (LAN) qua IP công khai:** relay gửi IP công khai của người gửi
     khi bắt tay và của từng người nhận trong `MEMBER_JOINED`. Nếu hai bên trùng
     IPv4 công khai (hoặc cùng tiền tố IPv6 `/64`), khả năng cao họ ở sau cùng
     một router → người gửi chuyển thẳng người đó sang croc 1-1 ngay sau `ready`
     (tất cả máy cùng mạng chuyển song song để tận dụng LAN, không tính vào tải
     upload ra Internet). Sau 15 giây kiểm tra: nếu không đi được `lan`/`direct`
     (ví dụ CGNAT) hoặc chậm hơn rõ rệt so với hub (Wi-Fi nghẽn), rút ngược về
     hub **từng người một**.
  2. **Khác mạng (`--route auto`):** người gửi đo tốc độ tải lên $x$ của mình từ
     khung `STATS` (hub gửi mỗi 2 giây ngay từ lúc mở phòng, đóng băng $x$ khi
     có phiên 1-1 đầu tiên). Mỗi 10 giây, lấy người nhận chậm nhất trên hub (tốc
     độ $r$); nếu $r \times 1.5 < x / (m + 2)$ (khi đang tải lên, hoặc $m + 1$
     khi tải lên xong, với $m$ là số người đang đi 1-1) **và** người đó còn ít
     nhất 30 giây trên hub, thì chuyển **từng người một** sang croc 1-1.
  3. **Kiểm chứng và rút về nếu không nhanh hơn:** 15 giây sau khi chuyển, tốc
     độ 1-1 phải đạt ít nhất **$1.05 \times$** tốc độ hub trước đó mới giữ lại.
     Nếu chậm hơn, người gửi hủy tiến trình con và gửi lệnh `hub` để kéo người
     nhận quay lại đọc tiếp từ đệm đĩa của hub (không mất dữ liệu nhờ dùng chung
     định dạng file dở) và ở lại hub tới hết phiên.
  - Có thể ép thủ công bằng `--route hub` (luôn qua relay nhóm) hoặc
    `--route direct` (chuyển tất cả sang croc 1-1 ngay sau `ready`).

---

## Tóm tắt một lần gửi file

### 1. croc 1-1

1. Người gửi chạy `croc send file` → nhận mã 3 từ, đăng ký với **relay**.
2. Người nhận nhập mã → relay ghép hai bên (**client–server**).
3. Hai bên chạy **PAKE** từ mã đó → có chung khóa mã hóa.
4. Thử đường nhanh nhất: **cùng LAN** (UDP multicast) → **đục lỗ NAT** (Tailcat)
   → cuối cùng mới **qua relay**.
5. File được **chia khối 32 KB, nén, mã hóa AES-GCM**, gửi qua **nhiều kết nối
   TCP song song** (**P2P** nếu đi thẳng được).
6. Nếu đứt, chạy lại: chỉ các khối còn thiếu được gửi (**resume**).

### 2. multi-send

1. Người gửi chạy `croc send --receivers N file` → kết nối vào phòng `multi:`
   trên relay nhóm, giữ chỗ **đệm đĩa**, rồi **bắt đầu tải 1 bản mã hóa duy nhất**
   (khối 32 KB, AES-GCM bằng `dataKey`, kèm SHA-256 cuối mỗi file) lên đệm ngay
   lập tức (không có phòng chờ).
2. Từng người nhận chạy `croc --multi CODE` (vào sớm, vào muộn hay nối lại đều
   được) → chạy **PAKE riêng** với người gửi qua khung `DIRECT` → (duyệt tay nếu
   bật `--approve`) → nhận `session` đã mã hóa (chứa `dataKey`, danh sách file,
   `doneToken`).
3. Người nhận gửi `ready` (kèm `receiverID` và các điểm nối lại từ file dở +
   sidecar) → người gửi cấp slot và gửi `START(k)` để hub phát từ bản ghi `k`
   trong đệm đĩa ở tốc độ riêng của người đó.
4. Nếu `--route auto`: người cùng IP công khai chuyển thẳng sang **tiến trình con
   croc 1-1** (LAN); người ở mạng khác được theo dõi qua `STATS` và chuyển **từng
   người một** sang 1-1 khi có lợi. Sau 15 giây, nếu 1-1 không nhanh hơn hub thì
   tự động rút về hub mà không mất phần đã tải.
5. Khi nhận đủ và khớp SHA-256 (hoặc croc 1-1 xong), người nhận gửi `done` kèm
   `doneToken` qua kênh hub. Khi đủ N slot hoàn thành hoặc người gửi bấm Ctrl+C,
   phòng đóng và relay **xóa sạch file đệm đĩa**.

---

## Bảng đối chiếu croc 1-1 và multi-send theo từng tầng

| Tầng / Khía cạnh | croc 1-1 | multi-send | Trạng thái |
| --- | --- | --- | --- |
| **Ứng dụng — PAKE & mã** | SPAKE2 (`p256`) sinh 1 khóa phiên | Dùng lại `pakekey`/`codephrase`, chạy PAKE riêng cho từng người nhận để cấp `dataKey` chung (2 tầng khóa) | **Dùng lại + mở rộng** |
| **Ứng dụng — Mã hóa** | AES-256-GCM (`src/crypt`) | Dùng lại AES-256-GCM, mã hóa 1 lần; thêm bản ghi `chunk`/`file-end` (SHA-256)/`all-end` và `doneToken` | **Dùng lại + mở rộng** |
| **Ứng dụng — Chia khối & nén** | Khối 32 KB, có nén | Khối 32 KB xác định (`RecordIndex`), **không nén** trên đường hub (đường 1-1 vẫn nén như croc) | **Thay đổi** |
| **Ứng dụng — Duyệt & giới hạn** | 1-1, không có hàng đợi duyệt | Thêm `--approve`, giới hạn đoán mã, `KICK`, cấp slot theo `receiverID` | **Thêm mới** |
| **Ứng dụng — Đệm đĩa relay** | Không có | `src/multispool`: lưu luồng mã hóa vào `*.spool`, đọc độc lập, xóa khi người gửi thoát | **Thêm mới** |
| **Ứng dụng — Resume** | File dở cấp sẵn kích thước + `utils.MissingChunks` | Dùng lại đúng định dạng file dở của croc 1-1 (chuyển qua lại giữa hub và 1-1 không mất dữ liệu) + thêm tệp sidecar | **Dùng lại + mở rộng** |
| **Giao vận — Bắt tay relay** | Cổng TCP 9009, khung `src/comm` (≤ 64 KB) | Dùng lại nguyên vẹn, phân nhánh bằng tiền tố phòng `multi:` và giới hạn 120 lượt/phút | **Dùng lại + mở rộng** |
| **Giao vận — Đường ống dữ liệu** | 5–8 kết nối TCP song song + UDP multicast LAN | Đường hub: **1 kết nối TCP ghép kênh** (`src/multiwire`, `PING`/stall timeout). Đường 1-1: gọi tiến trình con `croc` (`src/multidirect`) | **Thay đổi (hub) / Dùng lại (1-1)** |
| **Mạng & Liên kết — Vượt NAT** | LAN → Tailcat (DERP + đục lỗ) → relay | Đường hub đi outbound TCP qua relay nhóm; đường 1-1 dùng lại croc với relay công cộng + vá lỗi DERP/tăng `stagedRelayDelay` lên 1 s | **Dùng lại + sửa lỗi** |
| **Mạng & Liên kết — Chọn đường** | Đua 1 lần ở đầu phiên (`auto`) | Đo `STATS` liên tục, phát hiện cùng mạng theo IP công khai, tự động chuyển sang 1-1 và rút về hub khi chậm (`src/multisend/route.go`) | **Thêm mới** |

---

## Những điểm cần lưu ý

So với bảng tóm tắt ban đầu của croc 1-1, theo mã nguồn hiện tại:

| Bảng ban đầu | Thực tế trong code |
| --- | --- |
| Khối 1 MB | Khối khoảng 32 KB (`models.TCP_BUFFER_SIZE / 2`) |
| 4–8 kết nối TCP | Theo số cổng relay (mặc định 5), tối đa 8 (riêng đường hub của `multi-send` dùng 1 kết nối TCP ghép kênh trên cổng 9009) |
| STUN + đục lỗ NAT | Do Tailcat/Tailscale (magicsock + DERP) đảm nhiệm, không phải code riêng của croc |
| Dữ liệu luôn P2P | P2P khi cùng LAN hoặc đục lỗ thành công; còn lại đi qua relay hoặc DERP (với `multi-send`, mặc định đi qua hub đệm đĩa và tách sang croc 1-1 khi nhanh hơn) |
| UDP Port 9009 | Cổng 9009 là cổng **TCP** của relay; phát hiện LAN dùng UDP multicast riêng |
