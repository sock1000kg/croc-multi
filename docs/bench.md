# Đo tốc độ: croc 1-1 so với multi-send (30/11/2026)

Lượt đo đầu tiên trên nhiều máy thật qua relay Azure. Cách chạy: [`test-steps.md`](test-steps.md);
bảng ma trận MVP vẫn ở [`multi-e2e-test.md`](multi-e2e-test.md).

## Điều kiện

| | |
|---|---|
| Relay | Azure `Standard_B1s` (1 vCPU burstable), Southeast Asia, cổng 9009 |
| Commit | `main` sau PR #19 (`7fc6c619`) |
| Người gửi | D, WSL2, mọi lượt |
| File | `bench-300M.bin`, dữ liệu ngẫu nhiên (không nén được), 314 572 800 byte = 300 MiB |
| Người nhận | `Nguyen-Do` (Windows, Git Bash), `jits-devops-computer` (Linux), `LongRonaldo`; mỗi người một mạng gia đình khác nhau |

Đường truyền của người gửi tới relay (`iperf3 -t 5`): **lên 283 Mbit/s, xuống 277 Mbit/s**.
Chưa đo `iperf3` của người nhận.

Cách tính:
- croc 1-1 không in dòng `bench:`, nên lấy `real` của `time` ở người nhận:
  `Mbit/s = 314 572 800 × 8 / giây / 10⁶`. Số này tính cả 1–2 s bắt tay với relay.
- multi-send lấy từ dòng `bench:`: đồng hồ bắt đầu khi tải lên bắt đầu (không tính phòng chờ).

## 1. croc 1-1 (bản gốc)

| Lần | Người nhận | Giây (`real`) | Mbit/s | croc tự báo |
|---|---|---|---|---|
| 1 | Nguyen-Do | 57.07 | 44.1 | 5.7 MB/s |
| 2 | Nguyen-Do | 78.00 | 32.3 | 4.1 MB/s |
| 3 | chưa rõ (máy Linux, ảnh chụp không thấy tên) | 55.54 | 45.3 | 5.8 MB/s |

## 2. multi-send, 1 người nhận

| Lần | Người nhận | Giây (người gửi) | Mbit/s | Giây (người nhận) | `uploaded` | `ratio` |
|---|---|---|---|---|---|---|
| 1 | jits-devops-computer | 97.90 | 25.7 | 97.68 | 314 947 292 | 1.001 |
| 2 | jits-devops-computer | 123.78 | 20.3 | 123.56 | 314 947 292 | 1.001 |
| 3 | Nguyen-Do | 66.77 | 37.7 | 66.53 | 314 947 292 | 1.001 |

Lần 2: lần vào đầu của người nhận rời phòng chờ (`[2] … rời phòng chờ`), lần vào lại (`[3]`)
chạy bình thường.

## 3. multi-send, 3 người nhận

Giây và Mbit/s theo dòng `bench: role=send-peer` của người gửi; "Cả nhóm" là dòng `role=send`
(tới khi người chậm nhất xong).

| Lần | LongRonaldo | Nguyen-Do | jits-devops-computer | Cả nhóm | `ratio` |
|---|---|---|---|---|---|
| 1 | 157.65 s · 16.0 | 160.28 s · 15.7 | 166.39 s · 15.1 | **166.39 s · 15.1** | 1.001 |
| 2 | 171.73 s · 14.7 | 174.00 s · 14.5 | 175.19 s · 14.4 | **175.19 s · 14.4** | 1.001 |
| 3 | 107.51 s · 23.4 | 109.29 s · 23.0 | 111.27 s · 22.6 | **111.27 s · 22.6** | 1.001 |

Mọi lượt: 3/3 `done`, không lỗi.

## Nhận xét

1. **Người gửi chỉ tải lên một lần, với mọi N.** `uploaded` = 314 947 292 byte ở cả N = 1 và
   N = 3 (`ratio` 1.001; 0,12 % là phần mã hóa và khung). Gửi cho 3 người bằng croc 1-1 phải tải
   lên 3 lần (≈ 944 MB). Đây là mục tiêu chính của multi-send và đã đạt.
2. **N = 1 nhanh ngang croc 1-1.** Cùng người nhận `Nguyen-Do`: multi 37.7 Mbit/s, croc 1-1
   32.3–44.1 Mbit/s. Hub không làm chậm một luồng đơn.
3. **Với N = 3, cả nhóm đi theo người chậm nhất.** Ba người nhận xong cách nhau chỉ 2–6 %, vì
   hub giữ tối đa 8 MB hàng đợi cho mỗi người nhận rồi chặn người gửi. Lần 3 (22.6 Mbit/s) xấp xỉ
   tốc độ của `jits-devops-computer` khi nhận một mình (20.3–25.7), tức người chậm nhất quyết
   định tốc độ chung, đúng thiết kế.
4. **Lần 1 và 2 của N = 3 (≈ 15 Mbit/s) chậm hơn người chậm nhất khi nhận một mình.** Khi đó
   relay gửi ra tổng ≈ 43–45 Mbit/s (3 × 300 MiB), lần 3 ≈ 68 Mbit/s. Relay ra được ít nhất
   277 Mbit/s (`iperf3 -R` của người gửi), nên băng thông VM có vẻ không phải chỗ nghẽn. Có thể
   là đường mạng quốc tế tới từng nhà mạng lúc đó, hoặc CPU của B1s. Lần sau cần xem
   **Percentage CPU** và **CPU Credits Remaining** của VM trong lúc chạy.
5. **Tốc độ dao động lớn giữa các lần** (cùng người nhận: 20.3 → 25.7, 14.4 → 22.6 Mbit/s), nên
   mỗi trường hợp cần chạy ít nhất 3 lần và so trung vị.
6. **Đồng hồ hai phía khớp nhau:** người gửi và người nhận lệch nhau 0.2 s ở mọi lượt N = 1.

## Lỗi giao diện thấy được

- N = 3, lần 1: dòng tiến độ của người gửi bị in chồng/tràn dòng
  (`… 4.2 MB/[2] LongRonaldo 93% …`). Dòng tiến độ có thể vẫn dài hơn chiều rộng terminal, nên
  `\r` không xóa được phần đã xuống dòng. Cần kiểm tra lại `truncateWidth` trong
  `src/cli/multi_ui.go` trên WSL.

## Còn thiếu để so sánh công bằng

- croc 1-1 với **từng** người nhận (chưa có số 1-1 của `jits-devops-computer` và `LongRonaldo`;
  lần 1-1 số 3 chưa rõ người nhận).
- Ghi lại lệnh người gửi croc 1-1 có `--no-local --transport relay` hay không; nếu không, croc có
  thể đi đường khác relay.
- Với N = 3: chạy **3 lượt croc 1-1 song song** (mỗi lượt một code) để so với multi `role=send`.
- `iperf3` (lên/xuống) của từng người nhận.
- Ảnh chụp **Network Out Total** và **Percentage CPU** của VM trong từng lượt.
