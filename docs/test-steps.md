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

## 8. Dọn dẹp (D)

1. Chép kết quả và ảnh biểu đồ vào `docs/multi-e2e-test.md` **trước**.
2. Rồi mới `cd deploy/terraform && terraform destroy` để tiết kiệm tín dụng.
