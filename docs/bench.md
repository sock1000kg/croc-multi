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
- Từ v2, dòng `bench: role=recv` có thêm `resumed=`: số byte đã có trên đĩa từ lần chạy trước.
- Từ v2, dòng `bench:` của người gửi (`role=send-peer`) và người nhận (`role=recv`) có `route=hub|1-1`
  và `path=`: đường croc 1-1 đã đi (`lan`, `direct`, `derp`, `relay`), `-` khi ở hub.
  `bytes`, `seconds` và `mbps` chỉ tính lần chạy này, nên khi so tốc độ chỉ dùng lượt có
  `resumed=0`.

## 1. croc 1-1 (bản gốc)

| Lần | Người nhận | Giây (`real`) | Mbit/s | croc tự báo |
|---|---|---|---|---|
| 1 | Nguyen-Do | 57.07 | 44.1 | 5.7 MB/s |
| 2 | Nguyen-Do | 78.00 | 32.3 | 4.1 MB/s |
| 3 | jits-devops-computer | 55.54 | 45.3 | 5.8 MB/s |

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

## Tổng hợp (Mbit/s mỗi người nhận)

"Số lần": số kết quả dùng để tính (ở N = 3, mỗi lần chạy cho 3 kết quả, một cho mỗi người nhận).
Ô chỉ có 1–2 lần đo thì chưa đủ tin cậy.

| Cách gửi | Người nhận | Số lần | Trung bình | Trung vị | Các lần đo |
|---|---|---|---|---|---|
| croc 1-1 | Nguyen-Do | 2 | 38.2 | 38.2 | 44.1, 32.3 |
| croc 1-1 | jits-devops-computer | 1 | 45.3 | 45.3 | 45.3 |
| croc 1-1 | LongRonaldo | 0 | — | — | |
| **croc 1-1** | **tất cả** | **3** | **40.6** | **44.1** | |
| multi N = 1 | Nguyen-Do | 1 | 37.7 | 37.7 | 37.7 |
| multi N = 1 | jits-devops-computer | 2 | 23.0 | 23.0 | 25.7, 20.3 |
| multi N = 1 | LongRonaldo | 0 | — | — | |
| **multi N = 1** | **tất cả** | **3** | **27.9** | **25.7** | |
| multi N = 3 | Nguyen-Do | 3 | 17.7 | 15.7 | 15.7, 14.5, 23.0 |
| multi N = 3 | jits-devops-computer | 3 | 17.4 | 15.1 | 15.1, 14.4, 22.6 |
| multi N = 3 | LongRonaldo | 3 | 18.0 | 16.0 | 16.0, 14.7, 23.4 |
| **multi N = 3** | **tất cả** | **9** | **17.7** | **15.7** | |

Percentage CPU của VM chỉ khoảng 5 % trong lúc chạy.

## Nhận xét

1. **Người gửi chỉ tải lên một lần, với mọi N.** `uploaded` = 314 947 292 byte ở cả N = 1 và
   N = 3 (`ratio` 1.001; 0,12 % là phần mã hóa và khung). Gửi cho 3 người bằng croc 1-1 phải tải
   lên 3 lần (≈ 944 MB). Đây là mục tiêu chính của multi-send và đã đạt.
2. **Mỗi người nhận, multi-send chậm hơn croc 1-1.** N = 1 trung bình 27.9 Mbit/s so với 40.6
   (≈ 69 %); N = 3 còn 17.7 (≈ 44 %). Với `Nguyen-Do` hai bên ngang nhau (37.7 so với 38.2), với
   `jits-devops-computer` multi chỉ bằng một nửa (23.0 so với 45.3). Mẫu còn nhỏ (1–3 lần mỗi ô).
3. **Nguyên nhân có khả năng nhất: croc 1-1 chạy song song nhiều kết nối TCP, multi-send chỉ một.**
   croc 1-1 mở một kết nối dữ liệu cho mỗi cổng relay trong banner (relay này có 5 cổng,
   9009–9013; `activateRelayDataChannels` trong `src/croc/croc.go`, tối đa 8). Multi-send dùng
   **một** kết nối TCP cho người gửi và một cho mỗi người nhận. Trên đường dài, có mất gói như
   Azure Southeast Asia → nhà mạng Việt Nam, mỗi luồng TCP (CUBIC) bị giới hạn khá thấp, nên
   nhiều luồng song song cộng lại nhanh hơn hẳn. CPU 5 % cho thấy relay không phải chỗ nghẽn.
   **Cần kiểm chứng:** chạy croc 1-1 với `--no-multi` (chỉ một kết nối); nếu tốc độ tụt xuống
   ngang multi N = 1 thì đúng là do số luồng.
4. **N = 3 chậm hơn N = 1 vì cả nhóm đi theo người chậm nhất *tại từng thời điểm*.** Ba người nhận
   xong cách nhau chỉ 2–6 %, vì hub giữ tối đa 8 MB hàng đợi cho mỗi người nhận rồi chặn người
   gửi. Tốc độ mỗi luồng dao động, nên lúc nào cũng có một người đang chậm, và nhóm đi theo người
   đó; kết quả thấp hơn tốc độ trung bình của từng người khi nhận một mình. Lần 3 (22.6) gần
   bằng `jits-devops-computer` khi nhận một mình (23.0), lần 1 và 2 (≈ 15) thấp hơn.
5. **Tốc độ dao động lớn giữa các lần** (cùng người nhận: 20.3 → 25.7, 14.4 → 22.6 Mbit/s), nên
   mỗi trường hợp cần chạy ít nhất 3 lần và so trung vị.
6. **Đồng hồ hai phía khớp nhau:** người gửi và người nhận lệch nhau 0.2 s ở mọi lượt N = 1.

## Lỗi giao diện thấy được

- N = 3, lần 1: dòng tiến độ của người gửi bị in chồng/tràn dòng
  (`… 4.2 MB/[2] LongRonaldo 93% …`). Dòng tiến độ có thể vẫn dài hơn chiều rộng terminal, nên
  `\r` không xóa được phần đã xuống dòng. Cần kiểm tra lại `truncateWidth` trong
  `src/cli/multi_ui.go` trên WSL.

