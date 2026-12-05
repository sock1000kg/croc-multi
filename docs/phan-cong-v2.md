# Phân công v2: đệm đĩa, nối lại, bỏ phòng chờ, chuyển sang croc 1-1

Bốn người: **D, N, T, L**, giữ vùng thư mục như [`phan-cong.md`](phan-cong.md). Đọc cùng
[`plan-v2.md`](plan-v2.md) (thiết kế, các quyết định D1–D26) và [`danh-doi.md`](danh-doi.md) (công thức,
lý do).
File này chia việc và chốt **cách cài đặt** để 4 người làm song song mà khi ghép không vỡ và code
vẫn sạch. Chỗ nào file này và `plan-v2.md` khác nhau thì **file này đúng** (nó chi tiết hơn); sửa
lại `plan-v2.md` trong cùng PR.

## 0. Nhánh và cách ghép

```
main ──► develop-v2 ──┬─ v2/T-contract   (V0, ghép đầu tiên)
                      ├─ v2/D-spool-hub
                      ├─ v2/N-sender
                      ├─ v2/L-receiver
                      └─ v2/T-direct-ui
```

- `develop-v2` tách từ `main` một lần (D tạo). Mọi nhánh tách từ `develop-v2` **sau khi**
  `v2/T-contract` đã ghép, và mở PR vào `develop-v2`, không vào `main`.
- Tên nhánh `v2/<người>-<việc>`. Mỗi PR nhỏ hơn ~800 dòng thay đổi (không tính test); việc lớn
  thì chia nhiều PR theo thứ tự trong mục 2.
- Trước khi đẩy: `go fix ./... && go vet ./... && go test ./...` (CI chạy `go fix` rồi
  `git diff --exit-code`). Rebase lên `develop-v2` mới nhất, không merge ngược `develop-v2` vào
  nhánh mình.
- Mỗi PR cần một người khác vùng duyệt. PR chạm `src/multiwire` hay `docs/contracts.md` cần T duyệt.
- Chỉ **T** sửa `src/multiwire` và `docs/contracts.md`. Ai cần thêm gì vào hợp đồng thì nhờ T, hoặc
  mở PR riêng chỉ sửa hợp đồng và T duyệt; không lén thêm khung/trường trong PR tính năng.
- Khi `develop-v2` qua đủ bài thử ở mục 4 thì mới mở một PR `develop-v2 → main`.

## 1. Vai trò v2

| Người | Việc | Vùng thư mục |
|---|---|---|
| **T** | Hợp đồng v2 (V0); gói mới bọc croc 1-1; giao diện người gửi | `src/multiwire/`, `docs/contracts.md`, `src/multidirect/` (mới), `src/cli/multi_ui.go` |
| **D** | Đệm đĩa, hub mới, cờ relay, deploy | `src/multispool/` (mới), `src/multihub/`, `src/tcp/` (phần multi), cờ relay trong `src/cli/cli.go`, `deploy/`, `tools/faultinject/` |
| **N** | Người gửi: bỏ phòng chờ, chỗ (slot), START, chọn đường, phê duyệt giữa lúc truyền | `src/multisend/`, phần gửi của `src/cli/multi.go` |
| **L** | Người nhận: file dở kiểu croc, tệp trạng thái, nối lại, chuyển sang 1-1; bài thử đầu-cuối và bench | `src/multirecv/`, phần nhận của `src/cli/multi.go`, `docs/test-steps.md`, `docs/multi-e2e-test.md`, `docs/bench.md`, `scripts/bench/` |

## 2. Mốc

```
Ngày 1      Ngày 2-6 (song song)                          Ngày 7-8        Ngày 9-10
V0 (T) ──┬─ D: V1a spool ─► V1b hub ───────────────┐
         ├─ N: V1c join/slot ─► V1d route + direct ┼─► V2 ghép ─► V3 Azure + bench
         ├─ L: V1e partial/resume ─► V1f direct ───┤
         └─ T: V1g multidirect ─► V1h UI ──────────┘
```

| Mốc | Ai | Phụ thuộc | Xong khi |
|---|---|---|---|
| V0 | T | — | `develop-v2` có mọi kiểu/hằng/hàm của mục 3.1, có test; `contracts.md` đã sửa; ba người kia đồng ý |
| V1a | D | V0 | `multispool` có test (mục 3.2) |
| V1b-1 | D | V1a | Hub phát từ spool, `START`/`STOP`, bỏ lockstep và khóa phòng (mục 3.3); ngày 3 |
| V1b-2 | D | V1b-1 | `STATS`, cờ relay, tách file, deploy (mục 3.3) |
| V1c | N | V0 (thử với hub thật trong bộ nhớ, hub cũ cũng được) | Bỏ phòng chờ, slot, START (mục 3.4) |
| V1d | N | V1c, V1g (`pickMove`/`keepDirect` thử bảng ngay; số đo thật cần `STATS` của V1b-2) | Chọn đường từng người một, kiểm tra, đưa về hub (D23–D25), gọi `multidirect.Send` |
| V1e | L | V0 | File dở kiểu croc, tệp trạng thái, `resumePoints` (mục 3.5) |
| V1f | L | V1e, V1g | Nhận lệnh `direct` và `hub`, gọi `multidirect.Receive` |
| V1g | T | V0, V1b-3 (chỉ cho `onStatus`) | `multidirect` + bài thử rủi ro (mục 3.6) |
| V1b-3 | D | — | Tệp trạng thái của croc con (`CROC_MULTI_STATUS_FILE`, D25; mục 3.3) |
| V1h | T | V0 (ghép sau V1c) | Giao diện người gửi mới (mục 3.7) |
| V2 | L dẫn, cả nhóm | tất cả V1 | `TestV2FullInMemory` và bài thử một máy ở mục 4 qua |
| V3 | D dẫn, cả nhóm | V2 | Relay Azure dựng lại với spool trên `/mnt`; ma trận ở mục 4 qua; số đo vào `docs/bench.md` |

**Không chờ nhau:** sau V0 ai cũng có đủ kiểu và chữ ký hàm, và `go test ./...` vẫn xanh.

- **Không ai viết hub giả riêng.** Mọi bài thử ghép dùng hub thật trong bộ nhớ:
  `multihub.New(cfg)` + `multihub.Pipe()`, như `src/multirecv/hub_integration_test.go` và
  `src/multisend/m1_integration_test.go` đang làm. Hai hub giả của hai người sẽ hiểu hợp đồng khác
  nhau, và lỗi chỉ lộ ra ở V2.
- **Trước khi V1b ghép, hub cũ vẫn chạy được với code mới**, vì nó bỏ qua khung lạ: `START`/`STOP`
  bị bỏ qua, mọi người nhận nhận `DATA` từ bản ghi 0 (lockstep như cũ), không có `STATS`. Người nhận
  nối lại vẫn đúng (khối đã có thì so sánh, mục 3.5); chỉ người vào muộn là chưa được (hub cũ khóa
  phòng). Vậy N và L ghép được với nhau **trước** V1b, và D đổi hub bên dưới mà không ai phải sửa.
- D làm V1b thành **hai PR**: V1b-1 (spool + `START`/`STOP` + bỏ lockstep và khóa phòng; ngày 3) rồi
  V1b-2 (`STATS`, cờ relay, tách file, deploy). Sau V1b-1 người vào muộn và nối lại từ `k > 0` thử
  được trên hub thật.
- T thử `multidirect` với `croc relay` chạy cục bộ, không cần hub.
- **Điểm ghép giữa chừng (cuối ngày 5, L dẫn, 30 phút):** `develop-v2` có V0 + V1b-1 + V1c + V1e;
  chạy bài 1, 2, 7 của mục 4 trên một máy. Hỏng thì sửa ngay, không đợi V2.

## 3. Quyết định cài đặt (đọc kỹ phần của mình và phần mình gọi tới)

### 3.1 Hợp đồng v2 (T, mốc V0)

Không đổi số phiên bản, không giữ tương thích (`plan-v2.md`, Context).

**Khung mới** trong `src/multiwire/wire.go` (mã tiếp theo số lớn nhất hiện có):

| Hằng | Chiều | Payload | Hàm tạo / đọc |
|---|---|---|---|
| `TypeStart` | gửi → hub | `memberID u16 \| fromRecord u64` | `StartPayload(id uint16, k uint64) []byte`, `ParseStart(p) (id, k, err)` |
| `TypeStop` | gửi → hub | `memberID u16` | `StopPayload(id)`, `ParseStop(p)` |
| `TypeStats` | hub → gửi | `ingestBytes u64 \| count u8 \| count × {memberID u16, deliveredBytes u64}` | `type Stats struct{Ingest uint64; Delivered map[uint16]uint64}`, `EncodeStats`, `ParseStats` |

- `JOIN` của người gửi: `version u8 | role u8 | maxReceivers u8 | totalSize u64`. Người nhận vẫn
  `version | role`. Thêm `JoinSenderPayload(maxReceivers uint8, total int64)` và
  `ParseJoin(p) (role, maxReceivers, total, err)` để hub và client không tự cắt byte.
- Xóa `ErrRoomLocked` khỏi code (giữ số 1 là "dự trữ" trong `contracts.md`, không dùng lại).
- Mọi số nhiều byte vẫn little-endian.

**Đánh số bản ghi** (`src/multiwire/index.go`, mới). Đây là chỗ dễ lệch nhất giữa người gửi,
hub và người nhận, nên chỉ có **một** hàm:

```go
// RecordIndex returns the position (0-based, counted over the whole DATA
// stream) of the record that carries byte offset of file fileIdx.
// offset must be a multiple of ChunkSize, or equal to sizes[fileIdx]
// (= that file's file-end record).
func RecordIndex(sizes []int64, fileIdx int, offset int64) (uint64, error)
```

- Quy tắc: file `j` chiếm `ceil(size_j / ChunkSize)` bản ghi chunk rồi 1 bản ghi file-end; file
  rỗng chỉ có file-end; sau file cuối là 1 bản ghi all-end.
- Đúng **chỉ khi** người gửi cắt khối cố định: N đổi `StreamFiles` sang `io.ReadFull` (mục 3.4).
  T viết test bảng; N thêm test so `RecordIndex` với luồng thật của `StreamFiles`.

**Thông điệp điều khiển** (JSON trong `DIRECT`). Hiện có **hai** bản `controlMessage` khác nhau
(`src/multisend/client.go:36` và `src/multirecv/stream.go:23`). Gộp thành một kiểu trong
`src/multiwire/control.go`, và cả N lẫn L xóa bản riêng của mình:

```go
type Control struct {
    Type       string       `json:"t"`                    // ready | progress | done | fail | direct | hub
    ReceiverID string       `json:"rid,omitempty"`        // ready: 32 ký tự hex (16 byte)
    Resume     []FileResume `json:"resume,omitempty"`     // ready
    Bytes      *int64       `json:"bytes,omitempty"`      // progress, done
    OK         *bool        `json:"ok,omitempty"`         // done
    Reason     string       `json:"reason,omitempty"`     // fail
    Token      []byte       `json:"token,omitempty"`      // done
    Secret     string       `json:"secret,omitempty"`     // direct (gửi → nhận)
}
type FileResume struct {
    Idx      int   `json:"idx"`
    Verified bool  `json:"ok"`
    FirstGap int64 `json:"gap"` // bội của ChunkSize, hoặc = size nếu đã ghi đủ nhưng chưa kiểm băm
}
```

Thêm hằng tên loại (`ControlReady = "ready"`, ...) để không gõ chuỗi tay.
Thêm sau V0 (D25, T): `ControlHub = "hub"` (gửi → nhận, không có trường nào).

**Phạm vi V0 để `develop-v2` luôn xanh** (thay đổi chạm cả hai đầu của dây đi trong **một** PR):

- `JOIN` mới được đổi ở cả hai đầu trong V0: `multisession.NewLink` / `Dial` thêm tham số
  `total int64` (người nhận truyền `0, 0`; `multisend` truyền `session.TotalSize`), hub đọc bằng
  `ParseJoin`. Hub chưa dùng `TotalSize` (V1b-1 dùng). Mọi test dựng `JOIN` tay được sửa theo.
- `ErrRoomLocked` **còn** trong code tới V1b-1 (hub cũ còn gửi nó); V1b-1 xóa cả hằng lẫn chỗ dùng.
- `multiwire.Control` có trong V0, nhưng N và L tự đổi sang nó và xóa bản `controlMessage` riêng
  trong PR đầu tiên của mình (V1c, V1e). Hai bên đổi lúc nào cũng được, vì JSON giống nhau, trừ
  `progress` bỏ trường `files` không ai đọc.

**Kiểm chứng V0:** `go fix ./... && go vet ./... && go test ./...` qua; test bảng cho mọi khung
mới (có một test so byte hex cố định của `STATS`), `ParseJoin` từ chối `JOIN` 3 byte kiểu cũ,
`RecordIndex` có file rỗng và bản ghi kết thúc; N, D, L xác nhận trong PR là chữ ký đủ cho việc
của họ.

### 3.2 `src/multispool` (D, V1a)

```go
type Config struct{ Dir string; MaxRoomBytes, MaxTotalBytes, MinFreeBytes int64 }
func NewManager(cfg Config) (*Manager, error)           // tạo Dir, xóa mọi *.spool còn sót
func (m *Manager) Open(room string, total int64) (*Spool, error) // giữ chỗ; ErrRoomTooLarge, ErrSpoolFull
func (s *Spool) Append(frame []byte) error               // chỉ một goroutine gọi (người gửi)
func (s *Spool) Len() uint64
func (s *Spool) NewReader(from uint64) *Reader
func (r *Reader) Next(ctx context.Context) ([]byte, error) // chặn tới khi có bản ghi; ErrClosed khi spool đóng
func (s *Spool) Close() error                             // đánh thức mọi Reader, xóa file, trả chỗ
```

- Lưu **nguyên khung DATA đã mã hóa** (cả 6 byte đầu khung) để bộ ghi của hub gửi thẳng, không
  encode lại.
- Tên file: `<hex(sha256(room)[:8])>-<8 ký tự hex ngẫu nhiên>.spool`, không bao giờ là tên phòng.
  Phần ngẫu nhiên để hai spool của cùng một phòng (cái cũ đang đóng, cái mới đang mở) không đụng nhau.
- Giữ chỗ theo `total × 1.01 + 1 MiB`: phần dư là nonce/tag/đầu khung (~0,12 %).
- Ghi thẳng bằng `WriteAt`, **không** dùng `bufio`: bộ đệm sẽ giữ bản ghi lại khi người gửi chậm,
  người nhận phải chờ đầy 1 MiB. Bản ghi đọc được ngay khi `Append` trả về. Reader đọc bằng
  `ReadAt` trên file riêng mở chế độ chỉ đọc (an toàn khi đọc song song).
- Giữ chỗ trên đĩa tính cả phần các spool đang mở đã giữ mà chưa ghi, để hai phòng lớn không cùng
  qua được bước kiểm tra rồi làm đầy đĩa.
- `Append` quá phần đã giữ chỗ trả `ErrRoomTooLarge` (người gửi nói sai `totalSize`).
- Báo có dữ liệu mới: một `chan struct{}` bị đóng rồi thay mới mỗi lần `Append`, dưới `RWMutex`.
  Không dùng `sync.Cond` (không chờ được cùng `ctx`).
- Dung lượng trống: `diskusage.NewDiskUsage(dir).Available()`, kiểm tra trong `Open`.
- Kiểm chứng: test ghi/đọc; Reader chặn rồi tỉnh khi có dữ liệu; vượt giới hạn; `Close` xóa file;
  khởi động lại thì xóa file sót.

### 3.3 Hub (D, V1b)

- Tách `hub.go` thành `hub.go` / `sender.go` / `receiver.go` / `stats.go` (`plan-v2.md` §2).
- `room` có thêm `spool *multispool.Spool`, tạo trong `serveSender` từ `totalSize` của JOIN.
  Không đủ chỗ thì gửi `ERROR bad-frame "file larger than this relay's buffer (X GB)"` rồi đóng.
- `member` thay `queue` bằng:
  - `control chan []byte` (sức chứa 64): ACK, DIRECT, PING, ERROR;
  - `data atomic.Pointer[dataCursor]`, với `dataCursor{reader *multispool.Reader, cancel func()}`.
    `START` tạo cursor mới (hủy cái cũ); `STOP` hủy và đặt `nil`;
  - `delivered atomic.Uint64` (cho STATS).
- Goroutine ghi của mỗi người nhận: ưu tiên `control` (`select` không chặn trước), sau đó chờ
  `control` **hoặc** `reader.Next(ctx)`. `nil` trong `control` vẫn nghĩa là "đóng sau khung này".
- Kẹt: `StallTimeout` bao quanh **một** lệnh `Send`, bằng `time.AfterFunc(..., conn.Close)`. Không
  dùng `SetWriteDeadline` (`comm.Comm` xóa hạn mỗi lần đọc; xem `phan-cong.md`, M1a).
- Bỏ `locked`, `QueueBytes`, `enqueue`. Giữ: giới hạn số kết nối (`maxReceivers`), idle timeout,
  PING, KICK, `bad-frame`, log ngắn tên phòng.
- `STATS` mỗi 2 giây cho người gửi **từ lúc mở phòng**, kể cả khi chưa có người nhận (D24: người gửi
  đo $x$ trước khi ai vào).
- `serveSender` thoát → `spool.Close()` **trước** khi báo `sender-gone`, để không ai đọc tiếp.
- Cờ relay: bỏ `--multi-queue-mb`; thêm `--multi-spool-dir`, `--multi-spool-max-gb`,
  `--multi-room-max-gb` (số nguyên GiB: `internal/cli` không có cờ số thực),
  `--multi-spool-min-free-mb`; đổi `Usage` của `--multi-stall-timeout`. Hub nhận
  `multispool.Config` trong `multihub.Config.Spool`, qua `tcp.WithMultiHub` có sẵn.
- Deploy: biến `relay_spool_dir` (mặc định `/mnt/croc-spool`) và `relay_spool_max_gb` (3) trong
  unit systemd. `ExecStartPre=+install -d ...` tạo thư mục mỗi lần khởi động (vì `/mnt` bị xóa
  khi VM dừng), `ReadWritePaths` cho phép ghi dù `ProtectSystem=strict`.
- `tools/faultinject`: chế độ `stall` vẫn dùng được, giờ chỉ người đó bị loại.
- Kiểm chứng: người nhận không đọc không làm chậm người khác; `START(k)` phát từ bản ghi k;
  `STOP` rồi `START(k2)`; người vào sau khi có DATA vẫn vào được; người gửi thoát thì file spool biến
  mất; JOIN quá lớn bị từ chối.
- **V1b-3, tệp trạng thái của croc con (D25, `plan-v2.md` §4b):**
  - `croc.Options.StatusFile`; CLI đọc từ biến môi trường `CROC_MULTI_STATUS_FILE` (không thêm cờ);
  - bộ đếm byte `atomic.Int64`, cộng ngay cạnh `c.TotalSent += int64(n)` trong vòng gửi khối
    (`src/croc/croc.go`); `TotalSent` tự về 0 mỗi file nên không dùng;
  - khi `Send` chạy, một goroutine ghi `{"path":"…","bytes":N}` mỗi giây, ghi đè tại
    chỗ bằng `os.WriteFile` (không đổi tên file tạm: trên Windows đổi tên đè lên file đang bị đọc thì
    lỗi "Access is denied", đã gặp khi thử 03/12).
    `path`: `lan` (đường relay nhưng route ngang hàng), `relay`, `direct` (tailcat đi thẳng), `derp`
    (tailcat không đi thẳng), `""` (chưa chọn), lấy từ `selectedDataTransport` và
    `peerToPeerDataPath()`;
  - kiểm chứng: gửi croc 1-1 thật qua relay cục bộ với biến môi trường đặt: cuối cùng `bytes` bằng
    kích thước file và `path` khác rỗng. Không đặt biến thì không có file nào được tạo.

### 3.4 Người gửi (N, V1c + V1d)

**Cấu trúc `sendSession` (viết lại):** một goroutine **điều phối** duy nhất giữ mọi trạng thái
(`slots`, `members`, đường đi); các goroutine khác chỉ gửi sự kiện qua channel, giống cách hiện
tại chỉ goroutine chính sửa `ready/pending`. Không thêm mutex cho trạng thái.

```go
type slot struct {
    receiverID string
    member     uint16    // kết nối hiện tại; 0 khi đang rớt
    route      Route     // RouteHub | RouteDirect
    started    time.Time // lúc START đầu tiên (đồng hồ bench, D13)
    done       bool
}
```

- `StreamFiles` chạy ngay trong một goroutine. Đổi đọc sang `io.ReadFull` để mọi khối trừ khối
  cuối của file đúng `ChunkSize` (`RecordIndex` dựa vào đó). Lỗi tải lên là lỗi cả phiên.
- `join.go` (mới), cho mỗi `MEMBER_JOINED`: goroutine riêng chạy `authorizeReceiver` (giữ nguyên,
  với guess limiter và approver), rồi chờ `ready`. Gửi kết quả cho điều phối; điều phối quyết định:
  - `ReceiverID` đã có slot → gắn kết nối mới vào slot đó (người cũ quay lại);
  - chưa có và còn slot (`len(slots) < N`) → tạo slot;
  - hết slot → `multisession.Reject(link, id, "locked")` + `KICK`.
  Sau đó `START(RecordIndex(...))` từ `Resume` (file chưa `Verified` đầu tiên, tại `FirstGap`;
  không có thì 0), hoặc chuyển 1-1 nếu slot đã ở `RouteDirect`.
- Slot **không bao giờ được trả lại**: người đã vào luôn có thể quay lại (D2, D5). Người gửi thoát
  khi mọi slot `done` hoặc khi Ctrl+C (D3).
- Xóa: `lobby.go` (`run`, `drainEvents`, `kickPending`), `--timeout`, `SendOptions.Timeout`,
  `TestLobbyTimeout`, `TestTimeoutDoesNotCutTransfer`. Giữ `guessLimiter`, `authorizeReceiver`,
  `parseMemberJoined`, `kick` (chuyển sang `join.go`).
- `approve.go`: ctx của approver = ctx của phiên; thêm `pause, resume func()` (UI gắn vào, mục 3.7),
  gọi `pause` ngay trước câu hỏi và `resume` ngay sau khi có câu trả lời.
- `done`: vẫn `CheckDoneToken(dataKey, memberID hiện tại của slot)` (D6).
- `route.go` (V1d), hai hàm thuần, test bảng (công thức và lý do: `danh-doi.md` mục 8.6):

  ```go
  type HubPeer struct {
      ID        uint16
      Rate      float64 // byte/giây ở hub, 10 giây gần nhất của STATS
      Remaining int64   // byte còn thiếu
  }
  // pickMove (D23): người chậm nhất ở hub, nếu Rate*1.5 < x/(direct+2) khi hub còn đang
  // nhận file (x/(direct+1) khi đã đủ) và Remaining/Rate >= 30 s. direct = số người đang 1-1.
  func pickMove(peers []HubPeer, x float64, direct int, uploadDone bool) (id uint16, ok bool)
  // keepDirect (D25): true khi directRate >= 1.05*hubRateBefore, bất kể đường đi.
  // directRate: số byte trong 10 giây gần nhất của tệp trạng thái / 10.
  func keepDirect(directRate, hubRateBefore float64) bool
  ```

  - Hằng số cố định: cửa sổ đo 10 giây, xét lại mỗi 10 giây, kiểm tra 15 giây sau khi chuyển, hệ
    số 1.5 và 1.05, tối thiểu 30 giây còn lại.
  - `x` (D24): tốc độ `Ingest` trong 10 giây gần nhất **khi chưa có croc con nào**; giữ nguyên từ
    lúc croc con đầu tiên chạy. Tải lên xong trước đó thì giữ số cuối. `uploadDone` khi
    `Ingest` = kích thước JOIN.
  - Điều phối: mỗi lần chỉ một người đang được thử; chưa có kết quả `keepDirect` thì không chuyển
    người khác. Mỗi người chuyển sang 1-1 tối đa một lần.
  - `keepDirect` trả `false`: hủy croc con của người đó (D22), gửi `Control{Type: hub}`; khi nhận lại
    `ready{resume}` thì `START(RecordIndex(...))` như người nối lại. Người đó ở hub tới hết lượt.
  - `--route hub`: không bao giờ chuyển. `--route direct`: chuyển mọi người ngay sau `ready`, không
    chạy `keepDirect`.
- Chuyển 1-1 **chỉ khi lượt gửi đủ điều kiện D21**; không đủ thì mọi người nhận ở lại hub và
  `--route direct` báo lỗi ngay khi khởi động. Chuyển: `STOP(member)`, gửi
  `Control{Type: direct, Secret: codephrase.Generate()}`, rồi `multidirect.Send(ctx, …)` trong
  goroutine riêng, với `ctx` gắn vào slot đó (D22). Kết quả cuối vẫn là `done` có token qua hub,
  không phải mã thoát của tiến trình con.
- `manifest.go`: `buildManifest` trả thêm `exclusions []string` (đường dẫn, tính từ mỗi thư mục
  được truyền vào, của mọi mục bị bỏ qua) và `directOK bool` + lý do, tính theo D21. Bước (4) của
  D21 gọi `croc.GetFilesInfoWithExactExclusionsContext(ctx, paths, false, false, nil, exclusions)`
  rồi so tập (đường dẫn, kích thước) và thư mục rỗng với manifest. Viết thành hàm thuần
  `sameFileSet(manifest, crocInfos, crocEmpty) bool` để test bảng.
- `PeerProgress`: thêm `Route string`; trạng thái `started` thay `sending` cho từng người
  (`ID ≥ 2`), giữ `uploaded` cho cả phiên.
- Kiểm chứng: 3 người nhận vào cách nhau 5 giây, người đầu xong trước; người thứ N+1 nhận "locked";
  người rớt rồi vào lại giữ đúng slot cũ; Ctrl+C in tóm tắt và thoát mã 1.

### 3.5 Người nhận (L, V1e + V1f)

- **Ghi kiểu croc 1-1 (D7):**
  - mở bằng `root.OpenFile(path, O_RDWR|O_CREATE, 0600)`, rồi `Truncate(size)` nếu kích thước
    khác;
  - không còn `CreateTemp` / `PublishNew`;
  - file rỗng: tạo ngay khi `New`;
  - sai băm: `root.Remove(path)`, bỏ file khỏi tệp trạng thái, gửi `fail`.
- **Tệp trạng thái (D8):** `--out/.croc-multi-<manifestID[:16]>.json`.

  ```go
  type sidecar struct {
      ReceiverID string        `json:"rid"`
      ManifestID string        `json:"manifest"` // hex sha256 của danh sách (path, size) đã sắp xếp
      Files      []sidecarFile `json:"files"`    // {path, size, verified}
  }
  ```

  - Ghi bằng `root.WriteFileAtomic` (`src/receivefs/root.go:298`) khi nội dung đổi (lúc bắt đầu,
    một file khớp băm hay bị xóa) và khi thoát; xóa sau khi gửi `done`. Không ghi mỗi 8 MiB: điểm
    nối lại đọc từ chính file dở (khối toàn 0), nên dữ liệu mới không làm đổi tệp trạng thái.
  - `manifestID` tính từ danh sách đã **làm sạch** qua `receivefs.ValidateEntries`, để hai lần chạy
    luôn ra cùng một số.
- `New(outDir, session, progress)` tự đọc tệp trạng thái (hoặc tạo mới với `ReceiverID` ngẫu nhiên)
  và ghi nó **trước** khi tạo file nào. File đích đã tồn tại chỉ được chấp nhận nếu có trong tệp
  trạng thái **và** đúng kích thước; ngược lại vẫn báo "destination already exists" như hiện tại.
  `Receiver.ReceiverID()` và `Receiver.Resume()` cho thông điệp `ready`.
- `resumePoints(root, sc, session) []multiwire.FileResume`:
  - file `verified` → `Verified: true`;
  - file khác → `utils.MissingChunks(path, size, multiwire.ChunkSize)`. Khoảng trống đầu tiên làm
    tròn xuống bội `ChunkSize`; không có khoảng trống thì `FirstGap = size`;
  - file chưa có → `FirstGap = 0`.
  - `MissingChunks` coi khối toàn số 0 là thiếu: tải lại khối đó, vô hại.
- `writeChunk`: `written` của file bắt đầu từ `FirstGap`; khối có `offset < written` vẫn đi nhánh
  so sánh như cũ. Khối sau khoảng trống ghi đè dữ liệu giống hệt: chấp nhận, không so sánh.
- `Close(keepPartial bool)`: lỗi mạng, `sender-gone`, Ctrl+C → giữ file và tệp trạng thái, in thông
  báo D16; dữ liệu sai (giải mã hỏng, sai băm) → xóa đúng file đó.
- Luồng `Receive`: Dial → `JoinSession` → đọc/tạo tệp trạng thái → `New` → gửi `ready` (kèm
  `ReceiverID`, `Resume`) → vòng lặp nhận `DATA` **và** `DIRECT`. `ReceiveStream` vẫn là lõi,
  nhưng có thêm giao diện `ControlStream` (= `Stream` + `ReceiveControl(ctx) (multiwire.Control,
  error)`); `Stream` giữ nguyên để test của `multisend` không phải sửa, stream không có
  `ReceiveControl` thì không bao giờ rời hub. Vòng lặp chạy hai goroutine đọc (DATA và control)
  đẩy vào channel; DATA tới trong lúc croc 1-1 chạy là gửi trước khi chuyển, bị bỏ.
- `progress`: số byte gồm cả phần đã có từ lần trước, để % của người gửi đúng.
- Đồng hồ người nhận: từ `DATA` đầu tiên **của lần chạy này**; dòng `bench:` thêm `resumed=<byte>`.
- **V1f, lệnh `direct`:**
  - ngừng đọc DATA, lưu tệp trạng thái, đóng `Receiver` với `keepPartial`;
  - gọi `multidirect.Receive(ctx, …)` (tiến trình con với `--out`, không `chdir`), qua
    `ReceiveOptions.Direct` (kiểu `multirecv.DirectFunc`; CLI gắn `multidirect.Receive` khi V1g
    ghép, `nil` thì `direct` trả ngay `ready{direct-failed}`). Thử lại 3 lần nằm ở `multirecv`. `ctx` bị hủy
    khi hub báo `sender-gone`, khi mất kết nối hub, hay khi Ctrl+C (D22): giữ file dở và tệp trạng
    thái, in thông báo D16;
  - mã thoát 0 thì đánh dấu mọi file `verified` (D9) và gửi `done{token}` qua hub.
- **V1f, lệnh `hub` (D25):** hủy `ctx` của croc con, chờ `Receive` trả về, lưu tệp trạng thái, mở lại
  `Receiver` từ tệp trạng thái, gửi `ready{rid, resume}` (không có `reason`), rồi đọc `DATA` tiếp.
  Cùng đường với `direct-failed`, chỉ khác là không gửi `reason`.
- Kiểm chứng:
  - kill ở ~50 % rồi chạy lại cùng lệnh: chỉ tải phần thiếu (`resumed=` ≈ phần đã có);
  - người gửi khởi động lại với cùng file: người nhận vẫn nối tiếp;
  - file lạ cùng tên trong `--out` vẫn bị từ chối;
  - sửa 1 byte trong file dở rồi nối lại: sai băm, file bị xóa, báo `fail`.

### 3.6 `src/multidirect` (T, V1g)

Một gói nhỏ chạy croc 1-1 **như tiến trình con** (D20), để `multisend` và `multirecv` không tự dựng
dòng lệnh croc (tránh hai bản cấu hình lệch nhau). Không gọi `croc.New` trong tiến trình của mình:
bài thử 02/12 cho thấy `Quiet` thay `os.Stderr` của cả tiến trình (làm tắt giao diện, và là chỗ
tranh chấp dữ liệu toàn cục duy nhất), còn tắt `Quiet` thì croc in mật khẩu relay ra màn hình.

```go
type Options struct {
    Relay, RelayPass string // rỗng (bình thường): relay công cộng của croc; test đặt relay cục bộ
    Secret     string
    Paths      []string // chỉ người gửi: đúng các đối số người dùng đưa (croc tự duyệt thư mục)
    Exclusions []string // chỉ người gửi: từ buildManifest (D10), tính từ **bên trong** mỗi thư mục
                        // trong Paths ("sub/fifo", không phải "share/sub/fifo"), như croc --exclude-file
    OutDir     string   // chỉ người nhận
    Debug      bool     // giữ đầu ra của con (với --debug) trong file log tạm
}
type Status struct {
    Path  string // "lan" | "direct" | "derp" | "relay" | "" (chưa chọn)
    Bytes int64  // byte croc con đã gửi
}
// onStatus được gọi khoảng mỗi giây với nội dung tệp trạng thái của croc con (D25); có thể nil.
func Send(ctx context.Context, o Options, onStatus func(Status)) error // trả lỗi khi con thoát khác 0 hay ctx hủy
func Receive(ctx context.Context, o Options) error
// ReceiveFunc trả một multirecv.DirectFunc dùng Receive với cấu hình relay của base (CLI gắn vào
// ReceiveOptions.Direct).
func ReceiveFunc(base Options) func(ctx context.Context, secret, outDir string) error
// hàm thuần, test bảng; exe và thư mục tạm do Send/Receive truyền vào để test không cần I/O.
// Lỗi khi một đường dẫn loại trừ có dấu phẩy (croc tách --exclude-file theo dấu phẩy).
func command(ctx context.Context, exe, tempDir string, o Options, receive bool) (*exec.Cmd, error)
```

- `command` dựng lệnh (test so chuỗi được):
  - chương trình: `os.Executable()`, tức chính binary `croc` đang chạy;
  - cờ toàn cục **trước** lệnh con: `--yes --no-update-check --ignore-stdin --quiet` (`--debug` thay
    `--quiet` khi `Debug`), **không** có `--transport`, và không có `--relay` trừ khi `Options.Relay`
    đặt (chỉ test): croc con dùng relay công cộng của croc và `auto` (D20, quyết định
    03/12; thứ tự LAN → tailcat đi thẳng → relay công cộng). Thiếu
    `--ignore-stdin` thì croc gửi coi stdin là pipe nếu nó không phải terminal, đọc stdin làm dữ liệu
    và không bao giờ gửi file (đã thử 03/12). Người nhận thêm
    `--overwrite --out DIR`;
  - người gửi: `send --exclude-file <exclusions nối bằng dấu phẩy> <paths...>` (bỏ
    `--exclude-file` khi danh sách rỗng);
  - môi trường: `CROC_SECRET`, `CROC_CONFIG_DIR=<thư mục tạm rỗng>` (không đặt `CROC_PASS`: relay
    công cộng dùng mật khẩu mặc định; xóa thư mục tạm khi con
    thoát), không đưa bí mật lên dòng lệnh; bỏ `CROC_SECRET`, `CROC_PASS`, `CROC_RELAY`,
    `CROC_RELAY6`, `CROC_CONFIG_DIR`, `CROC_MULTI_STATUS_FILE`, `CROC_STORE_TOKEN` của tiến trình
    cha (thiếu bước này thì `CROC_RELAY` của người dùng đổi relay của con); người gửi thêm
    `CROC_MULTI_STATUS_FILE=<thư mục tạm đó>/status.json`. `Send` đọc file mỗi giây (bỏ qua khi chưa
    có, đọc lỗi, hay nội dung không phải JSON hợp lệ: file được ghi đè tại chỗ nên có thể bắt gặp lúc
    rỗng hay ghi dở) và gọi `onStatus` với lần đọc hợp lệ gần nhất;
  - stdout/stderr của con: bỏ đi (`io.Discard`); khi `--debug` thì ghi ra file log tạm.
- Vòng đời (D22, bắt buộc): `exec.CommandContext`; `cmd.Cancel` gửi `os.Interrupt`;
  `cmd.WaitDelay = 3 * time.Second`, sau đó SIGKILL. Trên Windows `Signal(os.Interrupt)` lỗi nên con
  bị kill sau `WaitDelay`: test file dở vẫn còn.
- Thứ tự và đường lui (không dùng hẹn giờ; đã thử: croc nhận không thấy người gửi thì tự thoát mã 1
  sau ~1–5 giây (relay cục bộ: ~1 giây), còn croc gửi không có người nhận thì chờ mãi):
  1. người gửi **khởi động con trước**, rồi mới gửi `direct{secret}`;
  2. người nhận chạy con; con thoát khác 0 thì thử lại tối đa 3 lần, cách nhau 2 giây (file dở được
     giữ, nên lần sau nối tiếp);
  3. vẫn hỏng thì người nhận gửi lại `ready{resume}` kèm `Reason: "direct-failed"`; người gửi hủy con
     của slot đó, đặt slot về `RouteHub` (không thử 1-1 lại) và `START(k)` từ điểm nối lại mới.
- Kiểm chứng (T):
  - test bảng cho `command`: thứ tự cờ (cờ toàn cục trước lệnh con), không có bí mật trên dòng
    lệnh, `CROC_CONFIG_DIR` trỏ vào thư mục rỗng, bỏ `--exclude-file` khi danh sách rỗng;
  - test có `croc relay` cục bộ (bỏ qua khi `-short`): gửi một thư mục có symlink và FIFO với
    `Exclusions` từ `buildManifest`, so cây nhận được; kill người nhận ở giữa rồi chạy lại, chỉ phần
    thiếu được gửi; hủy `ctx` của người nhận khi người gửi đã chết, `Receive` trả về trong 5 giây;
  - người khác (N, L) chỉ gọi `Send`/`Receive`, không tự dựng `exec.Cmd`.
- Đã thử (02/12, xem `plan-v2.md`, "Spike results"): nối tiếp file dở qua CLI con; hai lượt 1-1
  cùng lúc; `--exclude-file` loại đúng các mục bị bỏ qua, kể cả FIFO (không bị mở); con thoát
  0,01 s sau `os.Interrupt`. V1g (05/12, `src/multidirect/*_test.go`): 4 lượt 1-1 cùng lúc qua
  `Send`/`Receive` đều đúng; code thử phải là code thật (`codephrase.Generate`): croc lấy phòng từ
  từ đầu tiên của code (hay 4 byte đầu với chuỗi khác), nên code tự đặt cùng tiền tố gặp nhau trong
  một phòng. **Còn phải thử:** Windows, đường đi thẳng qua NAT thật.

### 3.7 Giao diện người gửi (T, V1h)

- `src/cli/multi_ui.go`:
  - bỏ trạng thái phòng chờ (`start` "zero while in the lobby", dòng 38; dòng 156–173), dùng
    `started` của từng người;
  - thêm cột đường đi (`hub` / `1-1`, kèm `lan`/`direct`/`derp` khi biết). Người đi `1-1` cũng có số
    byte, lấy từ `Status.Bytes` (D17);
  - gắn `pause/resume` của approver: `pause` xóa dòng tiến độ và dừng ticker; `resume` vẽ lại.
- Tóm tắt cuối: `k/N xong`, liệt kê người chưa xong khi Ctrl+C.
- Dòng `bench:`: `role=send-peer` thêm `route=hub|1-1` và `path=lan|direct|derp|relay|-` (đường
  croc 1-1 đã đi; `-` khi ở hub hoặc chưa biết); `seconds` tính từ START của người đó (D13).
  `role=recv` cũng có `route=` và `path=` (nơi lần chạy kết thúc).
- Mỗi lần đổi đường, dòng sự kiện của người gửi ghi lý do (`PeerProgress.Reason` ở `started`):
  `cùng mạng với người gửi` (D26), `1-1 dự kiến nhanh hơn hub` (D23), `--route direct`,
  `1-1 chậm hơn hub` (D25/D26), `1-1 không đi được LAN` (D26), `croc 1-1 lỗi` (D22). Người vào thẳng
  1-1 (D26, `--route direct`) có dòng `[2] an nhận qua croc 1-1 (…)`. Người nhận in
  `croc 1-1 đi qua LAN` (hoặc kết nối thẳng, DERP, relay công cộng) khi croc con biết đường.
- `src/cli/multi.go` (phần gửi, N): bỏ `--timeout`, thêm `--route` (mặc định `auto`, kiểm tra giá
  trị ngay khi đọc cờ).
- Hợp đồng `multisend` → UI (V1h): `type Route string` với `RouteHub = "hub"`, `RouteDirect = "1-1"`
  (cùng kiểu cho `slot.route` của N); `PeerProgress.Route` có ở `started`, và N gửi lại `started`
  với `Route` mới mỗi lần chuyển hub ↔ 1-1 (V1d). `PeerProgress.Path` (mới) mang
  `multidirect.Status.Path` trong `receiving` của người đi 1-1, cùng `Bytes = Status.Bytes`.
- Dòng tiến độ: `[2] binh hub 64% 23.6 MB/s | [3] an 1-1/lan 61% 23.1 MB/s | đã tải lên`. Bỏ
  "tải lên X MB/s": từ khi hub có đệm đĩa, tốc độ tải lên không còn bằng tốc độ người nhận nhanh
  nhất; chỉ báo khi đã tải lên xong. Dòng `bench:`:
  `bench: role=send-peer id=3 name=an-pc route=hub path=- bytes=… seconds=… mbps=… result=done`
  (`route` = đường lúc kết thúc).
- Kiểm chứng (T): `src/cli/multi_ui_test.go` viết lại bằng chuỗi `PeerProgress` giả (không cần
  mạng): người vào giữa lúc tải lên có đồng hồ riêng; cột `hub`/`1-1`; `pause` thì không vẽ, `resume`
  vẽ lại; Ctrl+C in đúng `k/N` và tên người chưa xong; dòng `bench:` có `route=`. UI chỉ đọc
  `PeerProgress`, nên T làm song song với N ngay khi V0 xong, không chờ V1c.

### 3.8 Quy tắc code chung

- Mỗi file mới mở đầu bằng comment: file làm gì, theo quyết định / mục hợp đồng nào
  (`// D7: croc-style partial files, see docs/plan-v2.md`).
- Comment trong code viết tiếng Anh như phần lớn codebase. Hàm thuần (không I/O) tách riêng để test
  bảng: `RecordIndex`, `pickMove`, `keepDirect`, `resumePoints`, gán slot.
- Lỗi bọc bằng `%w`. Lỗi đi tới người dùng in qua UI, không `fmt.Println` rải rác.
- Không thêm biến toàn cục mới, trừ biến để test thay thế (như `askApproval`).
- Không để `TODO` không tên người.
- Test cũ mã hóa thiết kế cũ thì **viết lại** cho đúng thiết kế mới, không sửa cho qua (danh sách
  ở `plan-v2.md`, "Existing tests and docs").

## 4. Bài thử ghép (V2, V3)

**V2, một máy** (L dẫn, relay `croc relay --ports 9109,9110,9111,9112,9113`, file 300 MiB):

| # | Bài thử | Đạt khi |
|---|---|---|
| 1 | 3 người nhận vào cách nhau 5 giây | Người vào trước xong trước; `sha256` khớp; `ratio` ≈ 1.00 |
| 2 | Kill một người ở ~50 %, chạy lại cùng lệnh | Cùng slot; `resumed=` ≈ phần đã có |
| 3 | `--route direct` | Xong qua croc 1-1 (LAN), `done` có token |
| 4 | Kill người nhận 1-1 giữa chừng, chạy lại | Nối tiếp từ file dở |
| 5 | Kill người gửi, chạy lại người gửi với cùng file, rồi người nhận | Người nhận nối tiếp |
| 6 | Người gửi thoát | Thư mục spool rỗng |
| 7 | Người thứ N+1 | Nhận "locked" |
| 8 | `--approve`, người mới vào giữa lúc truyền | Câu hỏi không bị dòng tiến độ đè |
| 9 | Một người không đọc (`tools/faultinject --mode stall`) | Chỉ người đó bị loại; người khác không chậm |

Thêm `TestV2FullInMemory` (L) chạy bài 1, 2, 7 trong bộ nhớ.

**V3, Azure** (D dẫn): dựng lại VM (`terraform apply`, playbook với `--multi-spool-dir
/mnt/croc-spool`). Chạy lại bảng ở `docs/bench.md`: croc 1-1, multi N = 1, N = 3, thêm `--route
auto` (ghi người nào bị chuyển sang 1-1) và một lượt người gửi bị giới hạn đường lên
(`--throttleUpload` nếu đã có, hoặc `tc`) để thấy trường hợp A của `danh-doi.md`.

## 5. Rủi ro theo người

- **T:** V0 trễ là cả nhóm trễ: chốt hợp đồng trong ngày 1, sửa sau bằng PR nhỏ. `multidirect`
  phải xong sớm (N và L phụ thuộc); phần đã thử ở 02/12 không cần thử lại, chỉ còn Windows và nhiều
  lượt cùng lúc.
- **D:** bộ ghi của hub chờ hai nguồn (control và spool), dễ rò goroutine khi STOP/START liên tục:
  test bằng `-race` và đếm goroutine sau test.
- **N:** điều phối duy nhất là chỗ dễ thành hàm 300 dòng: tách mỗi loại sự kiện một hàm `handleX`.
- **L:** đổi từ tệp tạm sang file đích là thay đổi an toàn dữ liệu: test kỹ sai băm, file lạ cùng
  tên và Windows (`Truncate` trên NTFS).

