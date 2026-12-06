# Multi-send so với croc 1-1: khi nào nhanh hơn, khi nào không

So sánh 4 cách gửi một file cho $n$ người nhận, theo chỗ nghẽn của mạng. Bench V3
(`docs/test-steps.md` §8) đo đúng 4 cách này trong các trường hợp ở mục 4 mà người dùng thật gặp.

| Cách gửi | Trong bench | Là gì |
|---|---|---|
| croc 1-1 lần lượt | `seq` | gửi cho từng người một, xong người này mới tới người kế tiếp |
| croc 1-1 song song | `par` | chạy $n$ lượt croc 1-1 cùng lúc, mỗi người một mã |
| multi-send chỉ dùng hub | `hub` | `croc send --route hub`: người gửi tải lên 1 bản, hub trên relay ghi ra đĩa và gửi cho từng người |
| multi-send tự chọn đường | `auto` | `croc send` (mặc định `--route auto`): như trên, nhưng chuyển từng người nhận sang croc 1-1 khi đường đó nhanh hơn (mục 2) |

## 1. Ký hiệu và giả định

| Ký hiệu | Ý nghĩa |
|---|---|
| $n$ | số người nhận |
| $s$ | kích thước file |
| $x$ | tốc độ tải lên của người gửi: giới hạn **mọi** đường người gửi dùng |
| $y$ | băng thông ra của relay nhóm tới người nhận (cộng lại): chỉ hub dùng |
| $z_i$ | tốc độ tải xuống của người nhận $i$ ($z$ khi mọi người như nhau): giới hạn mọi đường |
| $p_i$ | tốc độ đường croc 1-1 tới người $i$ khi không đi thẳng được (relay công cộng của croc); LAN và đi thẳng thì coi như không giới hạn |
| $w_i = \min(x, p_i, z_i)$ | tốc độ croc 1-1 tới người $i$ khi chỉ có một mình người đó |

Giả định:

- croc 1-1 chạy như người dùng chạy: thử LAN, rồi đường thẳng tailcat (chỉ với file từ 128 MiB),
  rồi relay công cộng của croc. Nó **không** đi qua relay nhóm, nên không dùng $y$. Tiến trình croc
  1-1 con của multi-send cũng vậy (plan-v2 D20).
- Thời gian tính **từ lúc bắt đầu gửi** tới lúc người đó nhận xong. "Cả nhóm" là lúc người cuối xong.
- Relay không đọc nội dung; CPU không phải chỗ nghẽn (đo được khoảng 5 %).

## 2. multi-send chọn đường thế nào (bản hiện tại)

Mọi người nhận bắt đầu ở hub. Hub ghi bản mã lên đĩa, nên mỗi người nhận đọc theo tốc độ của mình:
người nhanh không phải chờ người chậm. Người gửi đẩy file lên hub ngay khi mở phòng.

| Bước | Quy tắc (mã: `src/multisend/route.go`, `direct.go`) |
|---|---|
| Đo $x$ (D24) | Tốc độ hub nhận vào khi chưa có ai đi croc 1-1; giữ nguyên số đó từ lúc người đầu tiên chuyển (sau đó hub chỉ còn một phần $x$). Upload xong trước thì dùng số đo cuối. |
| Chuyển (D23) | Mỗi 10 s, lấy người chậm nhất đang ở hub, tốc độ hub $r$ của họ. Chuyển sang croc 1-1 nếu $1.5\, r < \dfrac{x}{m + 2}$ khi hub còn đang nhận file, hoặc $1.5\, r < \dfrac{x}{m + 1}$ khi hub đã đủ file ($m$: số người đang đi croc 1-1), và người đó còn ít nhất 30 s nữa mới xong ở hub. |
| Kiểm tra (D25) | 15 s sau khi chuyển: giữ croc 1-1 nếu nó nhanh hơn ít nhất 5 % so với tốc độ hub ngay trước khi chuyển, bất kể đi đường nào; nếu không, đưa về hub. Trong 15 s đó không chuyển thêm ai. |
| Một lần | Mỗi người chuyển tối đa một lần; đã quay về hub thì ở lại hub. croc 1-1 hỏng (sau 3 lần thử) thì cũng về hub (D22). |
| Cùng mạng (D26) | Người nhận có cùng IP công cộng với người gửi được chuyển ngay sau `ready`, không cần quy tắc trên. Sau 15 s về hub nếu croc 1-1 không đi LAN, hoặc nếu $1.5\, r_{LAN} < r_{hub}$; mỗi lần chỉ người chậm nhất về. |

Đổi đường không mất dữ liệu: hai đường dùng chung định dạng file dở, nên đi tiếp từ chỗ đã nhận.

Vì sao hệ số 1.5 và 5 %: chuyển một người tốn vài giây croc dựng kết nối và lấy bớt $x$ của người
khác, nên chỉ chuyển khi chắc thắng rõ. Nhưng một khi đã chuyển, người đó trả lại phần $y$ của mình
cho những người còn ở hub, nên giữ croc 1-1 chỉ cần không thiệt.

## 3. Công thức

### 3.1 Từng cách gửi

| Cách gửi | Người nhận $i$ xong lúc | Người gửi tải lên | Relay nhóm gửi ra |
|---|---|---|---|
| croc 1-1 lần lượt | tổng $\dfrac{s}{w_k}$ của những người gửi trước và chính nó (cộng vài giây dựng kết nối mỗi lượt) | $n s$ | 0 |
| croc 1-1 song song | $n$ luồng chia $x$; người bị $p_i$ hay $z_i$ giới hạn để phần thừa cho người khác. Cả nhóm: $\max\left(\dfrac{n s}{x}, \dfrac{s}{\min_i(p_i, z_i)}\right)$ | $n s$ | 0 |
| hub | $\max\left(\dfrac{s}{x}, \dfrac{s}{y_i}, \dfrac{s}{z_i}\right)$, $y_i$ là phần $y$ của người $i$ (chia đều cho những người còn đang nhận; người bị $z_i$ giới hạn để phần thừa cho người khác). Mọi người như nhau: $\max\left(\dfrac{s}{x}, \dfrac{n s}{y}, \dfrac{s}{z}\right)$ | $s$ | $n s$ |
| auto | khoảng $\min$(hub, croc 1-1) cho từng người, cộng thời gian đo và chuyển (mục 3.2) | $s$ + phần của những người đi croc 1-1 | phần của những người ở hub |

Hub chỉ dùng $y$, croc 1-1 không dùng $y$. Nên khi relay nhóm là chỗ nghẽn, croc 1-1 (lần lượt
hay song song) **có thể nhanh hơn hub**; đó là lý do có `auto`. Khi người gửi là chỗ nghẽn thì
ngược lại: croc 1-1 tải lên $n$ lần, hub một lần.

### 3.2 Chia người nhận giữa hub và croc 1-1

$m$ người đi croc 1-1 (đường không qua relay nhóm), $n - m$ người ở hub. Trên đường lên của người
gửi, hub là **một luồng** (một bản cho mọi người ở hub), mỗi người croc 1-1 là một luồng nữa; các
luồng chia đều $x$ (bỏ qua $z$ và $p$):

| Giai đoạn | Người ở hub | Người đi croc 1-1 |
|---|---|---|
| Hub còn đang nhận file ($m + 1$ luồng) | $\min\left(\dfrac{y}{n-m}, \dfrac{x}{m+1}\right)$ | $\dfrac{x}{m+1}$ |
| Hub đã đủ file ($m$ luồng) | $\dfrac{y}{n-m}$ | $\dfrac{x}{m}$ |

Người ở hub không nhận nhanh hơn tốc độ hub nhận vào, vì hub chỉ gửi được phần đã có trên đĩa.

**Điểm cân bằng:** chuyển tới khi hai đường cho tốc độ bằng nhau.

| Giai đoạn | Số người nên chuyển $m^*$ | Mỗi người được | Cả nhóm nhận |
|---|---|---|---|
| Hub còn đang nhận | $\dfrac{n x - y}{x + y}$ | $\dfrac{x + y}{n + 1}$ | $\dfrac{n}{n + 1}(x + y)$ |
| Hub đã đủ file | $\dfrac{n x}{x + y}$ | $\dfrac{x + y}{n}$ | $x + y$ |

Cách tính, khi hub còn đang nhận file:

1. Người đi croc 1-1 được $\dfrac{x}{m+1}$: đường lên $x$ chia cho $m$ luồng croc 1-1 và 1 luồng hub.
2. Người ở hub được $\dfrac{y}{n-m}$: đường ra $y$ chia cho $n - m$ người còn ở hub.
3. Cân bằng khi hai số bằng nhau: $\dfrac{y}{n-m} = \dfrac{x}{m+1}$.
4. Nhân chéo: $y(m + 1) = x(n - m)$, tức $y m + y = n x - x m$.
5. Đưa $m$ về một bên: $m(x + y) = n x - y$, nên $m^* = \dfrac{n x - y}{x + y}$.
6. Mỗi người được $\dfrac{x}{m^* + 1}$. Vì $m^* + 1 = \dfrac{n x - y + x + y}{x + y} = \dfrac{x(n + 1)}{x + y}$,
   số đó bằng $\dfrac{x + y}{n + 1}$.

Khi hub đã đủ file, luồng hub không còn dùng $x$, nên người croc 1-1 được $\dfrac{x}{m}$. Cân bằng:
$\dfrac{y}{n-m} = \dfrac{x}{m}$, tức $y m = x(n - m)$, nên $m^* = \dfrac{n x}{x + y}$ và mỗi người được
$\dfrac{x + y}{n}$.

Ví dụ trường hợp S của bench: $n = 3$, $x = 60$, $y = 30$. Hub còn nhận: $m^* = \dfrac{180 - 30}{90} = 1.7$,
mỗi người $\dfrac{90}{4} = 22.5$ Mbit/s. Hub đủ file: $m^* = \dfrac{180}{90} = 2$, mỗi người 30. Tức nên
chuyển 2 trong 3 người sang croc 1-1. Nếu không chuyển ai, mỗi người chỉ được $\dfrac{30}{3} = 10$
từ hub; nếu chuyển cả 3, mỗi người được $\dfrac{60}{3} = 20$.

Ở điểm cân bằng cả hai đường đều đầy,
nên cả nhóm nhận gần $x + y$, hơn cả "tất cả ở hub" ($y$) lẫn "tất cả croc 1-1" ($x$). Khi
$n x \le y$ thì $m^* \le 0$: không ai nên chuyển. Khi $x \gg y$ thì $m^* \approx n$: mọi người nên chuyển.

Quy tắc ở mục 2 không biết $y$ nên không tính thẳng $m^*$: nó chuyển từng người rồi đo lại, và tự
dừng gần $m^*$, vì mỗi lần một người rời hub, phần $y$ của người còn lại tăng còn phần $x$ của người
kế tiếp giảm. Hệ số 1.5 làm nó dừng sớm hơn $m^*$ một chút. Mỗi lần chuyển cách nhau ít nhất 15 s,
nên với file ngắn (dưới khoảng một phút) quy tắc không kịp chia hết.

Ví dụ $n = 10$, $x = 100$, $y = 200$ Mbit/s ($m^* = 2.7$ khi hub còn nhận, $3.3$ khi đủ file), tốc độ
mỗi người:

| Cách chia | Hub còn đang nhận | Hub đã đủ file |
|---|---|---|
| Tất cả ở hub ($m = 0$) | 20 | 20 |
| Tất cả croc 1-1 ($m = 10$) | 9.1 | 10 |
| $m = 3$ | 25 | croc 1-1: 33, hub: 28.6 |
| Cân bằng lý thuyết | 27.3 | 30 |

## 4. Theo từng trường hợp

Thời gian cả nhóm (người cuối xong). Mọi người nhận như nhau, trừ D; croc 1-1 đi thẳng được ($p$
không giới hạn), trừ khi ghi khác. "Bench" là tên trường hợp trong bench V3, và chỗ đặt giới hạn.

| Trường hợp | Bench | croc 1-1 lần lượt | croc 1-1 song song | hub | auto |
|---|---|---|---|---|---|
| **A**: $x$ nhỏ nhất, relay đủ cho mọi người ($n x \le y$) | `A`: $x$ ở máy gửi | $\dfrac{n s}{x}$ | $\dfrac{n s}{x}$ | $\dfrac{s}{x}$ | $\dfrac{s}{x}$: không chuyển ai (hub cho mỗi người $x$) |
| **B**: $y$ nhỏ nhất, người gửi mạnh ($x \ge n z$) | `B`: $y$ ở relay | $\dfrac{n s}{z}$ | $\dfrac{s}{z}$ | $\dfrac{n s}{y}$ | gần croc song song: mọi người chuyển dần, cách nhau 15 s |
| **S**: $x$ và $y$ cùng cỡ ($y < n x$, $x < n y$) | `S`: $x$ ở máy gửi, $y$ ở relay | $\dfrac{n s}{x}$ | $\dfrac{n s}{x}$ | $\max\left(\dfrac{s}{x}, \dfrac{n s}{y}\right)$ | lý tưởng $\dfrac{(n+1) s}{x + y}$ tới $\dfrac{n s}{x + y}$ (mục 3.2); thực tế chậm hơn một chút |
| **C**: $z$ nhỏ nhất, $n z \le \min(x, y)$ | không đo (ngoài đời người nhận khác nhau, tức là D) | $\dfrac{n s}{z}$ | $\dfrac{s}{z}$ | $\dfrac{s}{z}$ | $\dfrac{s}{z}$ cộng vài giây: mỗi người được thử croc 1-1 một lần, không nhanh hơn, quay về hub |
| **C** với $n z > \min(x, y)$ | | $\dfrac{n s}{z}$ | $\max\left(\dfrac{n s}{x}, \dfrac{s}{z}\right)$ | $\max\left(\dfrac{s}{x}, \dfrac{n s}{y}, \dfrac{s}{z}\right)$ | như A, B hay S tùy $x$, $y$, nhưng không dưới $\dfrac{s}{z}$ |
| **D**: một người chậm $z_1$, người khác nhanh | `real`: người nhận của nhóm khác nhau (25.8 tới 137) | tổng các $\dfrac{s}{w_k}$ | $\dfrac{s}{z_1}$ | $\dfrac{s}{z_1}$ | $\dfrac{s}{z_1}$ cộng vài giây (người chậm được thử croc 1-1 rồi về) |
| **LAN**: người nhận cùng mạng với người gửi | chỉ khi chạy bench với người nhận ở cùng mạng với máy gửi (một lớp) | tốc độ LAN, lần lượt | tốc độ LAN | cần cả $x$ lẫn $y$ | chuyển ngay sang LAN (D26): gần croc song song |
| Không đi thẳng được ($p_i$ nhỏ) | | $p_i$ thay vào $w_i$ | như trên | không đổi | quy tắc D25 đưa người đó về hub nếu croc 1-1 không nhanh hơn |

Thời gian chờ trung bình mới cho thấy khác biệt ở D: croc 1-1 lần lượt làm mọi người sau người
chậm phải chờ $\dfrac{s}{z_1}$, còn ba cách kia cho người nhanh xong ngay (hub có đệm đĩa nên người
nhanh không chờ người chậm).

**Tóm lại:**

| So với | auto nhanh hơn khi | auto bằng khi | auto chậm hơn khi |
|---|---|---|---|
| croc 1-1 lần lượt | $x$ hay $z$ là chỗ nghẽn (tới $n$ lần) | | $y$ là chỗ nghẽn, mỗi người chỉ thắng ít, và file ngắn: chuyển dần tốn thời gian |
| croc 1-1 song song | $x$ là chỗ nghẽn (tới $n$ lần); $x$ và $y$ cùng cỡ với nhiều người nhận (cộng thêm $y$) | $z$ là chỗ nghẽn; LAN | $y$ là chỗ nghẽn: vài giây tới vài chục giây chuyển dần |
| hub | $y$ là chỗ nghẽn và croc 1-1 đi được đường khác | $x$ là chỗ nghẽn | $z$ là chỗ nghẽn: vài giây thử croc 1-1 rồi quay về |

Ngoài tốc độ, multi-send luôn hơn croc 1-1: người gửi tải lên $s$ thay vì $n s$ (khi không ai
chuyển), một mã cho cả nhóm, một danh sách duyệt và một báo cáo cuối ai đã nhận đủ.

## 5. Dự đoán cho bench của nhóm

Giới hạn mặc định của bench (`docs/test-steps.md` §8): $x$ = 12 trong A; $y$ = 30 trong B và S;
$x$ = 60 trong S (`SPLIT_X_MBIT`, mặc định $2y$); $n = 3$. File: A 57 MiB = 478 Mbit; B và S
143 MiB = 1 199 Mbit; `real` 130 MiB = 1 090 Mbit. Phần không giới hạn lấy từ `iperf3` của lượt
đầu: $x \approx 230$, $z$ = 25.8 (người nhận số 1), 47.8 (số 2), 137 (số 3); giả định croc 1-1 đi
thẳng được (file từ 128 MiB). Số giây, cả nhóm:

| Trường hợp | croc 1-1 lần lượt | croc 1-1 song song | hub | auto | auto làm gì |
|---|---|---|---|---|---|
| A | 120 | 120 | 40 | 40 | không chuyển ai |
| B | 80 (46 + 25 + 9) | 47 | 120 | khoảng 55–60 | chuyển hai người, lúc khoảng 10 và 25 s; người thứ ba ở hub, vì khi tới lượt chỉ còn dưới 30 s |
| S | 92 | 60 | 120 | khoảng 60–65 (lý tưởng 40–53) | chuyển một người lúc 10 s, người thứ hai khi hub đã đủ file |
| real | 73 | 42 | 42–55 (tùy $y$ thật) | khoảng 45–55 | chuyển người số 1 nếu hub cho họ chậm hơn rõ |

Điều cần thấy ở bench:

- A: hub và auto nhanh gấp 3 lần croc 1-1 (đây là trường hợp multi-send được làm ra).
- B: hub thua croc 1-1 rõ, auto lấy lại gần hết. Đây là chỗ chia đường có ích nhất.
- S: auto nhanh gấp đôi hub. Với $n = 3$, quy tắc chỉ ngang croc 1-1 song song, chưa đạt mức lý
  tưởng $x + y$: hệ số 1.5 và mỗi lần chuyển cách nhau 15 s tốn gần hết phần lời. Lợi thế lớn hơn
  khi đông người nhận (mục 3.2).
- `real`: người nhận khác nhau (trường hợp D). Người nhanh xong sớm ở mọi cách trừ croc 1-1 lần
  lượt; người nhận số 1 quyết định thời gian cả nhóm. Nếu auto chậm hơn hub nhiều, quy tắc đang thử
  sai.

Bench V3 đầu tiên (`bench-v3-firstrunbench`, chỉ 2 người nhận cuối cùng) đo croc 1-1 lần lượt (ép
qua relay nhóm) và hub. Nó khớp phần đó của mô hình: A và C nhanh gấp 2.0 và 1.9 lần, B bằng nhau
vì croc 1-1 bị ép đi qua cùng $y$. Nó không đo croc 1-1 song song và auto trong A–D, tức không đo
việc chia đường; bench hiện tại đo cả hai.

## 6. Cái giá

- Relay cần chỗ trên đĩa cho mỗi phòng (giới hạn mỗi phòng và tổng). Trên Azure B1s dùng ổ tạm
  4 GiB `/mnt`, đủ cho demo 1–2 GB.
- Người gửi phải online tới người cuối (như croc song song): phòng sống theo kết nối của người gửi,
  người gửi thoát thì dữ liệu trên đĩa relay bị xóa ngay.
- Người nhận đi croc 1-1 thấy IP của người gửi; đường hub thì không.
- Mỗi lần chuyển đường tốn vài giây, và quy tắc phải thử mới biết croc 1-1 có nhanh hơn không.

## 7. Kết quả bench V3 (2026-12-06, `benchhai`)

$n = 3$, 3 lượt (`RUNS=3`, 48 vòng), relay nhóm `4.194.10.64` (Azure B1s, Southeast Asia). Giới hạn:
$x$ = 12 trong A; $y$ = 30 trong B và S; $x$ = 45 trong S (`SPLIT_X_MBIT=45`, thấp hơn mặc định 60 để
người nhận chậm nhất không thành chỗ nghẽn). File: `real` 130 MiB, A 57 MiB, B và S 143 MiB.

Người nhận (tải xuống từ relay, `iperf3 -R` trước bench):

| Người nhận | Máy | Tải xuống (Mbit/s) |
|---|---|---|
| r1 | VM Azure B1s, Japan East (không phải máy người dùng; mạng Azure nên rất nhanh) | 379 |
| r2 | `my-server` | 69.4 |
| r3 | máy Linux (thuandd) | 170 |

Thời gian cả nhóm (người cuối xong) và thời gian chờ trung bình, trung vị các lượt, giây:

| Trường hợp | Cách gửi | Lượt | Cả nhóm | Chờ trung bình |
|---|---|---|---|---|
| real | croc 1-1 lần lượt | 3 | 53.7 | 39.1 |
| real | croc 1-1 song song | 3 | 30.6 | 21.9 |
| real | hub | 3 | 36.8 | 18.7 |
| real | auto | 3 | 33.8 | 17.7 |
| A | croc 1-1 lần lượt | 2 | 141.7 | 94.5 |
| A | croc 1-1 song song | 2 | 130.6 | 129.2 |
| A | hub | 2 | 42.5 | 42.5 |
| A | auto | 2 | 42.6 | 42.5 |
| B | croc 1-1 lần lượt | 3 | 59.7 | 36.4 |
| B | croc 1-1 song song | 2 | 26.6 | 20.6 |
| B | hub | 3 | 133.6 | 113.7 |
| B | auto | 3 | 62.5 | 51.9 |
| S | croc 1-1 lần lượt | 3 | 111.7 | 73.8 |
| S | croc 1-1 song song | 3 | 96.6 | 80.6 |
| S | hub | 3 | 132.9 | 111.6 |
| S | auto | 3 | 82.4 | 73.1 |

auto so với các cách khác (cả nhóm):

| Trường hợp | so với croc 1-1 lần lượt | so với croc 1-1 song song | so với hub | auto kết thúc ở đâu (9 lần nhận) |
|---|---|---|---|---|
| real | nhanh hơn 1.6 lần | chậm hơn 1.1 lần | nhanh hơn 1.1 lần | hub 8, croc 1-1 đi thẳng 1 |
| A | nhanh hơn 3.3 lần | nhanh hơn 3.1 lần | bằng | hub 8 (r1 vắng ở lượt 2) |
| B | bằng | chậm hơn 2.4 lần | nhanh hơn 2.1 lần | croc 1-1 qua relay 3, đi thẳng 3, hub 3 |
| S | nhanh hơn 1.4 lần | nhanh hơn 1.2 lần | nhanh hơn 1.6 lần | hub 5, croc 1-1 qua relay 2, đi thẳng 2 |

So với dự đoán ở mục 3 và 5:

- **A**: đúng như mô hình. Hub và auto mất $\dfrac{s}{x} = \dfrac{478}{12} \approx 40$ s (đo 42.5), croc 1-1
  mất khoảng $\dfrac{n s}{x} = 120$ s (đo 131–142). auto không chuyển ai, nên bằng hub.
- **B**: hub mất $\dfrac{n s}{y} = \dfrac{3 \cdot 1199}{30} \approx 120$ s (đo 133.6). auto lấy lại hơn nửa
  (62.5 s, nhanh gấp 2.1 lần hub), nhưng vẫn chậm gấp 2.4 lần croc 1-1 song song. Người nhận hôm nay
  nhanh, nên croc 1-1 song song chỉ mất 26.6 s; auto đo ở 10 s rồi chuyển từng người cách nhau 15 s, và
  người cuối ở lại hub (3 trong 9 lần nhận) vì khi tới lượt chỉ còn dưới 30 s. Thời gian chuyển dần là
  phần thua, đúng như dòng "y là chỗ nghẽn" trong bảng tóm tắt ở mục 4.
- **S**: auto nhanh nhất (82.4 s), hơn cả croc 1-1 song song (96.6 s): hub và croc 1-1 được dùng cùng
  lúc. Mức lý tưởng ở mục 3.2 là $\dfrac{(n+1) s}{x + y} = \dfrac{4 \cdot 1199}{75} \approx 64$ s tới
  $\dfrac{n s}{x + y} \approx 48$ s; phần chênh là hệ số 1.5 và 15 s giữa các lần chuyển.
- **real** (không giới hạn): croc 1-1 song song nhanh nhất cho cả nhóm (30.6 s), auto sau 10 % (33.8 s)
  nhưng có thời gian chờ trung bình thấp nhất (17.7 s): người nhanh xong sớm ở hub. croc 1-1 lần lượt
  chậm nhất (53.7 s), vì người sau chờ người trước.

Về độ tin cậy:

- A (cả 4 cách) và croc 1-1 song song của B chỉ có 2 lượt hợp lệ. Ở vòng 21 (lượt 2, A, song song) bench
  dừng nhầm lượt của r1 khi nó đang chạy bình thường (98 %): bộ lọc log giữ thanh tiến độ của croc (dòng
  kết thúc bằng `\r`) tới cuối, nên `v3-guard.py` tưởng nó đứng yên quá 120 s. croc của r1 sau đó chờ
  người gửi quay lại mãi, nên r1 vắng vòng 22–25. Đã sửa `v3-guard.py` giữa chừng (từ vòng 26): giờ nó
  xem croc có còn chuyển dữ liệu không, không xem log.
- Vòng 26 (B, hub): r1 vào trễ 56.2 s (vừa được khởi động lại); tính từ lúc vào, cộng 3.0 s như những
  người khác: 67.45 s thay cho 120.61 s.
- r1 là VM trên mạng Azure, nhanh hơn người dùng thật nhiều. Trong `real` và B, nó làm croc 1-1 song
  song và người nhanh trông tốt hơn thực tế; người chậm nhất (r2, 69.4 Mbit/s) quyết định thời gian cả
  nhóm.
- Số liệu gốc: `docs/bench-v3-benchhai/` (`results.csv` và log từng vòng; không có file thử, và IP nhà
  của người gửi và r2, r3 được thay bằng `ip-sender`, `ip-r2`, `ip-r3`). Bảng trên là
  `scripts/bench/v3-summary.py docs/bench-v3-benchhai`.

## 8. Kết luận

Không có cách gửi nào nhanh nhất trong mọi trường hợp: cách nhanh nhất tùy chỗ nghẽn (mục 4), và bench
ở mục 7 khớp với mô hình đó. Theo từng tình huống người dùng gặp:

| Tình huống | Nên dùng | Vì sao (số đo ở mục 7, $n = 3$) |
|---|---|---|
| Người gửi có đường lên yếu (mạng nhà, 4G) và gửi cho nhiều người | multi-send (`auto` hay `hub`) | Người gửi chỉ tải lên 1 bản thay vì $n$ bản. A: nhanh gấp 3.1–3.3 lần croc 1-1; lợi thế tăng theo số người nhận. |
| Đường lên người gửi và relay nhóm cùng cỡ | multi-send `auto` | Dùng cả hub lẫn croc 1-1 cùng lúc, nên cộng được cả hai đường. S: nhanh nhất, gấp 1.2 lần croc 1-1 song song và 1.6 lần hub. |
| Relay nhóm yếu, người gửi mạnh, ít người nhận và họ đều nhanh | croc 1-1 song song | Không đi qua relay nhóm. B: 26.6 s, so với 62.5 s của `auto` (chuyển dần từng người tốn thời gian) và 133.6 s của hub. |
| Mạng bình thường, người nhận khác nhau | multi-send `auto` | Cả nhóm chỉ chậm hơn croc 1-1 song song 10 % (`real`: 33.8 so với 30.6 s), nhưng thời gian chờ trung bình thấp nhất (17.7 s), vì người nhanh xong sớm. |
| Người nhận cùng mạng LAN với người gửi | multi-send `auto` | Chuyển ngay sang croc 1-1 qua LAN (D26). Chưa đo trong bench này; theo mô hình ở mục 4. |
| Không muốn người nhận thấy IP của người gửi | multi-send `hub` (`--route hub`) | Chỉ đường hub giấu IP của người gửi (mục 6); chậm hơn `auto` khi relay là chỗ nghẽn. |
| Một người nhận | croc 1-1 | multi-send không có gì để chia sẻ. |

Không nên gửi croc 1-1 lần lượt cho từng người: nó chậm nhất hoặc gần chậm nhất ở mọi trường hợp đã đo
(`real` 53.7 s, A 141.7 s, S 111.7 s), vì người sau phải chờ người trước.

**Mặc định nên là `auto`.** Trong bench, `auto` nhanh nhất hoặc gần nhất ở A, S và `real`, và ở trường hợp
xấu nhất (B) vẫn nhanh gấp 2.1 lần hub. Ngoài tốc độ, multi-send còn cho một mã cho cả nhóm, danh sách
duyệt người nhận và báo cáo cuối ai đã nhận đủ, điều mà chạy nhiều lượt croc 1-1 không có.

Giới hạn của kết luận này:

- Bench chỉ có 3 người nhận. Lợi thế của multi-send ở A và S tăng khi đông người hơn (mục 3.2), còn
  phần thua của `auto` ở B (chuyển từng người cách nhau 15 s) cũng dài thêm.
- Một người nhận là VM Azure, nhanh hơn người dùng thật; người dùng thật làm croc 1-1 song song chậm
  đi, nhất là khi có người chậm (trường hợp D).
- Chỗ `auto` còn cải thiện được: chuyển nhiều người cùng lúc khi relay rõ ràng là chỗ nghẽn, để gần
  croc 1-1 song song hơn ở B.
