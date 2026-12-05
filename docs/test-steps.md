# Các bước chạy thử multi-send qua relay Azure

Dùng cho ma trận MVP (`phan-cong.md`, mốc MVP) và mọi lần đo trên nhiều máy thật. Giả định
giao diện terminal (việc của T) đã xong: người gửi và người nhận tự in thời gian và tốc độ.
Kết quả ghi vào [`multi-e2e-test.md`](multi-e2e-test.md); **không có gì tự lưu lại**, và biểu đồ
của VM mất khi VM bị xóa.

## 1. Dựng relay (D)

```bash
cd deploy/terraform && terraform apply
terraform output -raw public_ip            # IP mới mỗi lần apply
```

1. Sửa `ansible_host=<IP>` trong `deploy/ansible/inventory.ini`.
2. Build và triển khai từ `main`:

```bash
git checkout main && git pull
deploy/build.sh
cd deploy/ansible && ansible-playbook playbooks/relay.yaml
```

3. Kiểm tra: `nc -vz <IP> 9009` và `nc -vz <IP> 5201` đều mở (`iperf3` chạy sẵn trên VM).
4. Gửi IP cho cả nhóm. Mật khẩu relay là `relay_password` trong `deploy/ansible/vars.yaml`; gửi
   riêng, không dán vào nhóm chung.

## 2. Mỗi người chuẩn bị

```bash
git checkout main && git pull
go build -o croc .
git log --oneline -1                       # cả nhóm phải cùng một commit
export CROC_PASS=<mật khẩu relay>          # thay cho --pass, không lộ trong lịch sử shell
sudo apt install iperf3                    # nếu chưa có
```

Đo đường truyền của chính mình tới relay và ghi lại:

```bash
iperf3 -c <IP> -t 5                        # tải lên
iperf3 -c <IP> -t 5 -R                     # tải xuống
```

## 3. Mỗi lượt gửi

Người gửi:

```bash
croc --relay <IP>:9009 send --receivers <N> FILE
```

Người nhận (mỗi người một thư mục trống, có sẵn):

```bash
mkdir -p ~/nhan-<lượt>
CROC_SECRET=<CODE> croc --relay <IP>:9009 --out ~/nhan-<lượt> --multi
```

- Cờ toàn cục (`--relay`, `--out`, `--debug`) đứng **trước** `send` / `--multi`.
- Trên Linux và macOS, croc không nhận code trên dòng lệnh (người khác thấy được qua `ps`): người
  nhận đặt code vào `CROC_SECRET`, người gửi muốn tự chọn code cũng dùng `CROC_SECRET` thay cho
  `--code`. Windows thì nhận được `--multi <CODE>`.
- Thư mục `--out` phải có sẵn, giống croc 1-1; thiếu thì người nhận báo lỗi ngay, trước khi vào phòng.
- Bỏ `--code` để croc tự sinh code ba từ; gửi code cho người nhận.
- v2 bỏ cờ `--timeout` của người gửi: người gửi chờ đến khi đủ N người nhận xong hoặc Ctrl+C.
- Một máy chạy nhiều người nhận được, nhưng chung đường xuống: số đo đó không dùng để kết luận
  tốc độ.

Trong khi chạy, D mở Azure portal → VM → **Monitoring → Metrics**, chọn
**Network Out Total** và **Percentage CPU**. Chụp lại trước khi xóa VM. Network Out phẳng ở một
mức hoặc CPU gần 100% nghĩa là relay là chỗ nghẽn.

Sau mỗi lượt, mọi người nhận chạy `sha256sum <file>` và so với người gửi.

## 4. Ma trận

| Lượt | Người gửi | Người nhận | File |
|---|---|---|---|
| 1 | D | N, T, L | 100 MB |
| 2 | N | D, T, L | 100 MB |
| 3 | T | D, N, L | 1 GB |
| 4 | L | D, N, T | 1 GB |
| 5 | D | 8 người nhận: 4 máy × 2 terminal | 1 GB |

Tạo file thử: `head -c 100M /dev/urandom > 100m.bin`, `head -c 1G /dev/urandom > 1g.bin`.

**Đạt khi:** `sha256` khớp trên mọi máy; người gửi chỉ thoát sau khi mọi người nhận xong; số byte
tải lên ≈ kích thước file (dòng tóm tắt của người gửi), không nhân với N.

## 5. Thử lỗi

1. Tắt một người nhận (`Ctrl+C` hoặc tắt Wi‑Fi) ở khoảng 50%: những người khác vẫn nhận xong,
   người gửi báo người đó mất kết nối và thoát mã 1, máy đó không còn file dở.
2. Người thứ N+1 có code vào khi phòng đã đủ: bị từ chối `room-full`.
3. Người vào sau khi đã bắt đầu gửi: bị từ chối `room-locked`.
4. `croc --relay <IP>:9009 send FILE` / `croc --relay <IP>:9009 CODE` kiểu 1-1 vẫn chạy trên
   cùng relay.

## 6. Ghi kết quả

Người gửi và người nhận đều in dòng `bench:` khi xong (định dạng ở `phan-cong.md`, việc "Giao
diện terminal"). Lấy ra bằng:

```bash
croc ... 2> lượt-1.log; grep '^bench:' lượt-1.log
```

Mỗi người nhận một dòng trong `docs/multi-e2e-test.md`, số lấy từ dòng `bench: role=recv`:

| Lượt | Người nhận | iperf3 lên / xuống (Mbit/s) | bytes | seconds | mbps | `sha256` khớp |
|---|---|---|---|---|---|---|

Kèm cho mỗi lượt: dòng `bench: role=send` của người gửi (có `uploaded` và `ratio`, phải ≈ 1.00)
và ảnh Network Out / CPU của VM.

## 7. Thử v2 trên một máy (L dẫn, `phan-cong-v2.md` mục 4)

Bảng 9 bài và điều kiện đạt ở `phan-cong-v2.md` mục 4; phần này là cách chạy và cách đọc kết quả
phía người nhận. Mục 5 bài 1 và 3 ở trên là thiết kế v1 (xóa file dở, `room-locked`); v2 thay bằng
bài 2, 5, 7 dưới đây.

```bash
croc relay --ports 9109,9110,9111,9112,9113 --multi-spool-dir /tmp/croc-spool
head -c 300M /dev/urandom > 300m.bin
croc --relay 127.0.0.1:9109 send --receivers 3 300m.bin
mkdir -p ~/nhan-A
CROC_SECRET=<CODE> croc --relay 127.0.0.1:9109 --name A --out ~/nhan-A --multi 2> A.log
```

Người nhận, cái cần nhìn:

- Trong `--out` có `.croc-multi-<16 ký tự hex>.json` (tệp trạng thái) khi đang nhận hoặc bị ngắt;
  nó mất sau khi nhận xong. File đang nhận dở có **đủ kích thước** ngay từ đầu (giống croc 1-1),
  phần chưa nhận là byte 0.
- Bị ngắt (Ctrl+C, mất mạng, người gửi thoát): file dở và tệp trạng thái được giữ; người nhận in
  "chạy lại đúng lệnh này để nhận tiếp" (người gửi thoát thì in "Người gửi đã rời; ...").
- Chạy lại **đúng lệnh cũ, cùng `--out`**: in "Nối tiếp: đã có sẵn X", và dòng `bench:` có
  `resumed=` ≈ phần đã có; `bytes` chỉ là phần tải thêm. `sha256sum` vẫn phải khớp.
- File lạ trùng tên trong `--out` (không do lần chạy trước tạo) vẫn bị từ chối "destination
  already exists".
- Bài 3, 4 (`--route direct`): người nhận in "Chuyển sang nhận qua croc 1-1" rồi "Đã nhận xong qua
  croc 1-1". croc 1-1 hỏng 4 lần liền (lần đầu + 3 lần thử lại, cách 2 giây) thì in "Quay lại nhận
  qua relay" và nhận tiếp qua hub từ file dở.

- Người thứ N+1 (bài 7) nhận "session rejected: locked", thoát mã 1 và không để lại file nào trong `--out`.

Kết quả 05/12 (Windows, relay cục bộ, 300 MiB, `develop-v2` `cc9169a3` + sửa `reject` của L; bài 3, 4 thêm V1d):

| # | Kết quả |
|---|---|
| 1 | Đạt: 3 người vào cách nhau 5 giây, `sha256` khớp, `ratio=1.001` |
| 2 | Đạt: kill -9 người nhận lúc ~70 %, chạy lại cùng lệnh: cùng slot (đồng hồ `send-peer` tính từ START đầu), `resumed=228229120` = phần trên đĩa, chỉ tải thêm 82 MiB |
| 3 | Đạt (với V1d): `--route direct`, 2 người nhận xong qua croc 1-1 (đường `direct`), `done` có token, `sha256` khớp |
| 4 | Đạt: `taskkill /T` người nhận 1-1 ở ~45 %, chạy lại: cùng slot, croc con mới nối tiếp file dở (`resumed=144867328`), `sha256` khớp |
| 5 | Đạt: kill -9 người gửi, người nhận in thông báo D16 và giữ file dở; chạy lại người gửi rồi người nhận: nối tiếp, `sha256` khớp |
| 6 | Đạt: thư mục spool rỗng sau khi người gửi thoát, kể cả khi bị kill |
| 7 | Đạt sau khi sửa: trước đó người thứ 4 chỉ thấy `receive data: EOF` và giữ một file rỗng đủ kích thước + tệp trạng thái |
| 8 | Đạt về logic (stdin qua pipe): dòng sự kiện trong lúc hỏi được hoãn tới sau câu trả lời. Còn nên nhìn lại một lần trên terminal thật |
| 9 | Đạt: `go run ./tools/faultinject --relay 127.0.0.1:9109 --mode stall`, người đứng bị loại sau 30 s, 2 người còn lại đủ 32 MB |

`TestV2FullInMemory` (`src/multirecv/v2_integration_test.go`) chạy bài 1, 2, 6, 7 bằng `multisend.Send` và `multirecv.Receive` thật qua relay croc chạy trong cùng tiến trình (8 MiB, dưới 1 giây). `TestV2SenderRestart` cùng file chạy bài 5 và một người nhận chạy trước người gửi (chờ rồi vào; khoảng 5 giây vì người nhận thử lại mỗi 5 giây).

## 8. Bench V3: 4 cách gửi, theo từng chỗ nghẽn (D dẫn)

Các trường hợp ở `danh-doi.md` §4 mà người dùng thật gặp được tạo bằng `tc`, nên không cần chờ
mạng thật rơi vào đúng trường hợp. Mỗi trường hợp chạy 4 cách (bảng đầu `danh-doi.md`), thứ tự xoay
vòng mỗi lượt:

| Cách | Là gì |
|---|---|
| `seq` | croc 1-1 cho từng người lần lượt (thứ tự người nhận cũng xoay vòng) |
| `par` | croc 1-1 cho mọi người cùng lúc |
| `hub` | multi-send `--route hub` |
| `auto` | multi-send như bản phát hành (`--route auto`): chuyển người nhận sang croc 1-1 khi nhanh hơn |

croc 1-1 chạy như người dùng chạy: relay công cộng của croc, tự chọn đường (LAN, đi thẳng với file
từ 128 MiB, relay), giống tiến trình croc 1-1 con của multi-send. Chỉ hub đi qua relay Azure. Vì vậy
mỗi giới hạn đặt ở chỗ nó chặn được **mọi** đường. Người nhận không giới hạn gì:

| Trường hợp | Ngoài đời | Giới hạn (Mbit/s, mặc định) | Đặt ở đâu | File |
|---|---|---|---|---|
| `real` | mạng của nhóm như hiện tại; người nhận khác nhau (trường hợp D) | không | | 130 MiB |
| `A` ($x$ nhỏ) | người gửi dùng Wi-Fi yếu hay 4G | đường lên của người gửi `X_MBIT=12` | máy người gửi (`tc`, cần `sudo`) | 57 MiB |
| `B` ($y$ nhỏ) | relay nhỏ hay ở xa, người gửi mạnh | relay → mọi người nhận cộng lại `Y_MBIT=30` | VM relay (qua SSH) | 143 MiB |
| `S` (chia đường) | mạng nhà và một VPS nhỏ: $x$, $y$ cùng cỡ | đường lên người gửi `SPLIT_X_MBIT` (mặc định `2 × Y_MBIT` = 60) và relay → người nhận `Y_MBIT` | máy người gửi và VM | 143 MiB |

Không có trường hợp C ($z$ của mọi người bằng nhau và nhỏ nhất): ngoài đời người nhận khác nhau, và
khác nhau là trường hợp D, mà `real` đã có (người nhận chậm nhất của nhóm tải xuống 25.8 Mbit/s,
người nhanh nhất 137). Muốn giới hạn $z$ thì phải đặt trên máy từng người nhận (giới hạn trên relay
không chặn được croc 1-1 đi thẳng); công thức của C và D vẫn ở `danh-doi.md` §4.

File có kích thước để một lần truyền mất khoảng 40 s ở giới hạn (`TRANSFER_S`). B, S và `real` dùng
ít nhất 130 MiB (`MIN_MB`): croc chỉ thử đi thẳng với file từ 128 MiB, và quy tắc chọn đường của
multi-send cần vài chục giây (đo mỗi 10 s, kiểm tra sau 15 s). A không ai chuyển đường nên giữ file
nhỏ. Dự đoán cho từng trường hợp: `danh-doi.md` §5.

**Điều kiện trước khi bắt đầu:**

- Relay `4.194.10.64` chạy bản mới nhất của nhánh, và mọi người build `croc` từ cùng một commit có
  `scripts/bench/` (bản có sửa lỗi người gửi vào phòng của người nhận vừa thoát, và tailcat không có
  dữ liệu). Đứng ở thư mục gốc của repo.
- **Người gửi chạy trong Linux hoặc WSL**, có `sudo`: A và S giới hạn đường lên của máy gửi bằng
  `tc`. Người nhận chạy ở đâu cũng được (Git Bash trên Windows như lượt trước).

### Bước 1. Mọi người: tắt VPN và đo đường tới relay

VPN (ProtonVPN) làm mỗi kết nối tới Azure chỉ còn 20–25 Mbit/s ở lượt đo đầu; tắt VPN thì một kết nối
đạt khoảng 230 Mbit/s. VM có sẵn `iperf3` ở cổng 5201 (cài: `sudo apt install iperf3`; Windows: bản
`iperf3.exe` chạy trong Git Bash).

```bash
iperf3 -c 4.194.10.64 -p 5201 -t 5 -R   # người nhận: tốc độ tải xuống
iperf3 -c 4.194.10.64 -p 5201 -t 5      # người gửi: tốc độ tải lên
```

Gửi số `receiver` vào nhóm. Để giới hạn là chỗ nghẽn: người gửi tải lên nhanh hơn khoảng
1.5 × `SPLIT_X_MBIT`; mỗi người nhận tải xuống nhanh hơn khoảng 1.5 × `X_MBIT` và 1.5 × `Y_MBIT` / số
người nhận. Mặc định (12, 30, 60) hợp với nhóm: người nhận chậm nhất tải xuống 25.8 Mbit/s, người
gửi tải lên khoảng 230. Mạng chậm hơn thì D hạ các giới hạn ở bước 4.

### Bước 2. D: chọn tên lượt đo và chia slot

D chọn `BENCH_ID` (ít nhất 6 chữ thường, ví dụ `benchhai`) và gửi vào nhóm dòng này, cùng slot của
từng người (1, 2, 3):

```bash
export RELAY=4.194.10.64:9009 BENCH_ID=benchhai N=3 RUNS=2 CASES="real A B S" METHODS="seq par hub auto"
```

Mọi người dùng đúng dòng này. Muốn ngắn hơn, bớt `CASES` hoặc `METHODS`, nhưng mọi người phải giống
nhau.

### Bước 3. Mỗi người nhận: chạy script nhận

```bash
<dòng export của D>
export CROC_PASS='<mật khẩu relay>'
scripts/bench/v3-recv.sh 1     # số slot của mình: 1, 2 hoặc 3, không có dấu < >
```

Script in `checking in (waits for the sender)...` rồi chờ; chạy trước hay sau người gửi đều được.
Mỗi lượt xong in một dòng `round k (...): done`. File nhận được xóa sau mỗi lượt; log ở
`~/croc-v3-<BENCH_ID>/`.

### Bước 4. D: chạy script gửi

D cần SSH vào VM để đặt giới hạn $y$ (khóa `~/.ssh/azure_rsa` như lúc deploy, và IP của D nằm trong
`ssh_allowed_cidr`). Kiểm tra trước:

```bash
ssh -i ~/.ssh/azure_rsa croc@4.194.10.64 sudo tc qdisc show
```

Rồi (giới hạn khác mặc định thì thêm, ví dụ `export X_MBIT=12 Y_MBIT=30`):

```bash
<dòng export của bước 2>
export CROC_PASS='<mật khẩu relay>'
scripts/bench/v3-send.sh
```

Script hỏi mật khẩu `sudo` một lần (để giới hạn đường lên trong A và S). Đầu tiên là lượt điểm
danh: một multi-send nhỏ (1 MiB) mà mọi người nhận vào; script in IP công cộng của từng người
(`r1: …`, `r2: …`) và giới hạn $y$ theo các IP đó.

### Bước 5. Trong lúc chạy

Người gửi in từng lượt: `== round k: run r, case B, par, 143 MiB`, rồi thời gian xong của từng
người nhận (tính từ đầu lượt), và với multi-send thì đường mỗi người đã đi (`hub`, hay `1-1` cùng
LAN, đi thẳng, DERP, relay). Script tự đặt và gỡ giới hạn khi đổi trường hợp, kể cả khi Ctrl+C. Với
giới hạn mặc định, mỗi lượt (4 trường hợp × 4 cách) mất khoảng 25 phút, `RUNS=2` khoảng 50 phút.
Không dùng mạng cho việc khác trong lúc đo.

### Bước 6. Kết quả

Cuối cùng người gửi in bảng: thời gian cả nhóm (người cuối xong) và thời gian chờ trung bình của
từng cách, lấy trung vị qua các lượt; multi-send auto nhanh hay chậm hơn mấy lần so với từng cách
còn lại; và đường mà người nhận của auto đã đi. So với dự đoán ở `danh-doi.md` §5. Chi tiết ở
`bench-v3-<BENCH_ID>/results.csv`: mọi thời gian tính từ đầu lượt (với `seq`, người thứ k gồm cả
thời gian chờ k − 1 người trước); `ready` là lúc người nhận multi-send vào phòng (người nhận chờ người
gửi thử lại mỗi 5 s, nên có thể trễ tới 5 s). Log từng lượt nằm cạnh, đã che mật khẩu. Chép bảng và
file CSV vào `docs/bench.md`.

### Bước 7. Khi có sự cố

Người gửi tự xử lý các sự cố hay gặp (`scripts/bench/v3-guard.py`), ghi lý do ở cột `note`:

| Sự cố | Bench tự làm |
|---|---|
| Lượt croc 1-1 hỏng ngay (`EOF`: người gửi vào đúng lúc lần thử trước của người nhận đang thoát; croc mới tự vào lại phòng, nên hiếm) | Thử lại lượt đó, tối đa 5 lần (`note`: `tries=N`) |
| Người nhận không vào lượt croc 1-1 trong `ABSENT_S` (60 s) | Bỏ lượt (`absent`) |
| Lượt croc 1-1 không in gì trong `STALL_S` (120 s) (croc mới tự rời tailcat không có dữ liệu sau 20 s, nên hiếm) | Dừng lượt (`stall`), rồi gửi người nhận 1 MiB cùng mã để script của họ đi tiếp, không lệch lượt |
| Lượt multi-send thiếu người nhận | Kết thúc khi mọi người đã vào đều xong và đã chờ `ABSENT_S` (`absent`) |

Lượt chạy có người hỏng hoặc vắng không được tính vào trung vị (cột `failed runs`). Nếu một người
nhận bỏ dở cả bench, so sánh những người còn lại:

```bash
python3 scripts/bench/v3-summary.py bench-v3-<BENCH_ID> --without 2
```

Sửa tay một kết quả (ví dụ người nhận vào muộn vì lý do ngoài bench): thêm dòng
`round,slot,seconds,note` vào `bench-v3-<BENCH_ID>/adjust.csv` (`seconds` = `failed` để đánh dấu
hỏng); bảng tóm tắt liệt kê mọi sửa đổi.

| Sự cố còn phải làm tay | Cách xử lý |
|---|---|
| Máy một người nhận tắt rồi bật lại | Chạy lại `v3-recv.sh <slot>` với `FROM_ROUND=<lượt người gửi đang chạy>` |
| Người gửi dừng giữa chừng | Mọi người chạy lại với cùng `BENCH_ID` và `FROM_ROUND=<lượt chưa xong>` |
| Script bị kill hẳn, giới hạn còn lại | Trên VM: `ssh -i ~/.ssh/azure_rsa croc@4.194.10.64 sudo bash -s -- off < scripts/bench/shape.sh`; trên máy gửi: `sudo bash scripts/bench/limit.sh off` |
| Lượt điểm danh không xong | Kiểm tra mỗi người một slot khác nhau và cùng `BENCH_ID`, `N` |
| Không SSH được vào VM (máy gửi chạy WSL: MTU, xem dưới) | Bỏ B và S: `CASES="real A"` |
| Cả nhóm ở cùng một lớp | Chạy được: $x$ đặt ở máy gửi, $y$ đặt cho cả lớp. Người nhận cùng IP công cộng với người gửi thì multi-send auto chuyển họ sang LAN ngay (D26) |
| Muốn biết croc kẹt ở đâu | Chạy với `CROC_DEBUG=1`: log từng lượt có thêm dòng `--debug` của croc |

**Máy chạy WSL2: dùng chế độ mạng mirrored.** Ở chế độ NAT mặc định, WSL nằm sau một router ảo
trong Windows: thông báo "gói quá lớn" của router nhà (mạng PPPoE: MTU 1492) không tới được WSL, nên
với MTU 1500 thì SSH tới VM và git bị treo; còn nếu WSL khởi động lúc VPN đang bật, `eth0` giữ MTU của
VPN (1280) và tailcat đứng ở 0 byte (croc mới tự chuyển sang relay sau 20 s, nhưng chậm hơn). Đặt
MTU bằng tay (bench đầu tiên dùng 1400) chỉ chữa tạm và mất khi WSL khởi động lại. Cách sửa: thêm vào
`C:\Users\<tên>\.wslconfig`

```ini
[wsl2]
networkingMode=mirrored
```

rồi chạy `wsl --shutdown` trong PowerShell. WSL dùng chung card mạng của Windows (MTU 1500, nhận được
thông báo "gói quá lớn"), và không còn nằm sau thêm một lớp NAT, nên tailcat dễ đi thẳng hơn.

## 9. Dọn dẹp (D)

1. Chép kết quả và ảnh biểu đồ vào `docs/multi-e2e-test.md` **trước**.
2. Rồi mới `cd deploy/terraform && terraform destroy` để tiết kiệm tín dụng.
