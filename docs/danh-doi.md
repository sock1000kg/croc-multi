# Multi-send so với croc 1-1: khi nào nhanh hơn, khi nào không

So sánh 3 cách gửi một file cho $n$ người nhận, theo chỗ nghẽn của mạng:

- **croc 1-1 lần lượt:** gửi cho từng người một, xong người này mới tới người kế tiếp;
- **croc 1-1 song song:** chạy $n$ lượt croc 1-1 cùng lúc;
- **multi-send:** người gửi tải lên 1 bản, hub trên relay chép ra $n$ bản.

## 1. Ký hiệu

| Ký hiệu | Ý nghĩa |
|---|---|
| $n$ | số người nhận |
| $s$ | kích thước file |
| $x$ | tốc độ tải lên của người gửi |
| $y$ | băng thông ra của relay, chính xác hơn là của đường mạng từ relay tới người nhận |
| $z$ | tốc độ tải xuống của mỗi người nhận ($z_i$ nếu mỗi người khác nhau) |

Giả định:

- Cả 3 cách đều đi qua relay (để so cùng một đường). Croc 1-1 đi thẳng P2P thì bỏ các số hạng
  chứa $y$ khỏi công thức của croc 1-1; multi-send không đi thẳng được.
- Thời gian tính **từ lúc bắt đầu gửi** tới lúc người đó nhận xong (không phải độ dài lượt gửi
  riêng của người đó).
- Relay không đọc nội dung, CPU không phải chỗ nghẽn (đo được khoảng 5 %).

## 2. Công thức chung

Tốc độ = số nhỏ nhất trong các giới hạn; thời gian = $s$ / tốc độ.

| Cách gửi | Tốc độ mỗi người nhận | Người nhận thứ $j$ xong lúc | Người gửi phải chạy | Người gửi tải lên | Relay gửi ra |
|---|---|---|---|---|---|
| croc 1-1 lần lượt | $r = \min(x, y, z)$ | $\dfrac{j \cdot s}{r}$ | $\dfrac{n s}{r}$ | $n s$ | $n s$ |
| croc 1-1 song song | $\min\left(\dfrac{x}{n}, \dfrac{y}{n}, z\right)$ | $\max\left(\dfrac{n s}{x}, \dfrac{n s}{y}, \dfrac{s}{z}\right)$ (mọi người như nhau) | bằng người nhận cuối | $n s$ | $n s$ |
| multi-send | $\min\left(x, \dfrac{y}{n}, z\right)$ | $\max\left(\dfrac{s}{x}, \dfrac{n s}{y}, \dfrac{s}{z}\right)$ (mọi người như nhau) | bằng người nhận cuối | $s$ | $n s$ |

Khác biệt duy nhất giữa croc song song và multi-send là số hạng của người gửi: $\dfrac{x}{n}$
thành $x$. Hai cách dùng đường ra của relay như nhau ($\dfrac{y}{n}$), relay gửi ra $n s$ như nhau,
nên multi-send không đòi relay mạnh hơn hay tốn tiền server hơn.

**Khi người nhận khác nhau ($z_i$):**

| Cách gửi | Người nhận $i$ xong lúc |
|---|---|
| croc 1-1 lần lượt | tổng các $\dfrac{s}{\min(x, y, z_k)}$ của mọi người được gửi trước và chính nó |
| croc 1-1 song song | $\dfrac{s}{\min(x / n,\ y / n,\ z_i)}$ (người nhận chậm không dùng hết phần, phần thừa chia cho người khác) |
| multi-send hiện tại | $\max\left(\dfrac{s}{x}, \dfrac{n s}{y}, \dfrac{s}{\min_k z_k}\right)$: **cả phòng theo người chậm nhất**, vì hub chỉ giữ 8 MB mỗi người nhận |
| multi-send có đệm đĩa (đề xuất) | $\max\left(\dfrac{s}{x}, \dfrac{s}{z_i}, \dfrac{s}{f_i}\right)$, $f_i$ là phần đường ra relay của người $i$ (≥ $y/n$) |

## 3. Trường hợp A: $x$ nhỏ nhất (đường lên của người gửi yếu nhất)

Ví dụ: laptop Wi-Fi hay 4G gửi qua một relay tốt. Đây là trường hợp multi-send được làm ra để
giải quyết.

Khi $x < y$ và $x < z$:

| Cách gửi | Tốc độ mỗi người | Người nhận cuối xong lúc | Người gửi tải lên |
|---|---|---|---|
| croc 1-1 lần lượt | $x$ | $\dfrac{n s}{x}$ (người thứ $j$: $\dfrac{j s}{x}$) | $n s$ |
| croc 1-1 song song | $\dfrac{x}{n}$ | $\dfrac{n s}{x}$ | $n s$ |
| multi-send, A1: $y \ge n x$ | $x$ | $\dfrac{s}{x}$ → **nhanh gấp $n$** | $s$ |
| multi-send, A2: $x < y < n x$ | $\dfrac{y}{n}$ | $\dfrac{n s}{y}$ → **nhanh gấp $\dfrac{y}{x}$** | $s$ |

Ví dụ $n = 10$, $s = 1$ GB (8 000 Mbit), $x = 20$, $z = 100$ Mbit/s:

| Cách gửi | $y = 1\,000$ (A1) | $y = 100$ (A2) |
|---|---|---|
| croc 1-1 lần lượt (người cuối) | 4 000 s | 4 000 s |
| croc 1-1 song song | 4 000 s | 4 000 s |
| multi-send | **400 s** (gấp 10) | **800 s** (gấp 5) |

**Kết luận A:** multi-send thắng cả hai cách croc 1-1, mọi người nhận đều xong sớm hơn. Đây là lợi
thế chính, và nó cần relay có đường ra tốt hơn đường lên của người gửi ($y > x$).

## 4. Trường hợp B: $y$ nhỏ nhất (đường relay tới người nhận yếu nhất)

Ví dụ: relay ở xa, đường quốc tế bị nghẽn hoặc mất gói.

Khi $y < x$ và $y < z$:

| Cách gửi | Tốc độ mỗi người | Người nhận thứ $j$ xong lúc | Người nhận cuối xong lúc | Người gửi tải lên |
|---|---|---|---|---|
| croc 1-1 lần lượt | $y$ | $\dfrac{j s}{y}$ | $\dfrac{n s}{y}$ | $n s$ |
| croc 1-1 song song | $\dfrac{y}{n}$ | $\dfrac{n s}{y}$ | $\dfrac{n s}{y}$ | $n s$ |
| multi-send | $\dfrac{y}{n}$ | $\dfrac{n s}{y}$ | $\dfrac{n s}{y}$ | $s$ |

Ví dụ $n = 10$, $s = 1$ GB, $x = 200$, $y = 50$, $z = 100$ Mbit/s:

| Cách gửi | Người đầu xong | Người cuối xong | Trung bình |
|---|---|---|---|
| croc 1-1 lần lượt | 160 s | 1 600 s | 880 s |
| croc 1-1 song song | 1 600 s | 1 600 s | 1 600 s |
| multi-send | 1 600 s | 1 600 s | 1 600 s |

**Kết luận B:** người nhận cuối xong cùng lúc ở cả 3 cách, vì mọi bản đều phải đi qua đường ra yếu
của relay. Multi-send bằng croc song song; croc lần lượt còn tốt hơn về trung bình vì người đầu
xong sớm. Multi-send chỉ tiết kiệm upload của người gửi. Nếu croc 1-1 đi thẳng P2P được (bỏ $y$),
croc 1-1 thắng hẳn.

## 5. Trường hợp C: $z$ nhỏ nhất (đường xuống của người nhận yếu nhất)

Khi $z < x$ và $z < y$. Kết quả phụ thuộc $n$: khi đủ đông, tổng tốc độ của người nhận ($n z$)
vượt qua $x$ hay $y$ và chỗ nghẽn chuyển sang người gửi hoặc relay.

| Cách gửi | C1: $n z \le \min(x, y)$ (ít người nhận) | C2: $n z > \min(x, y)$ (nhiều người nhận) |
|---|---|---|
| croc 1-1 lần lượt | $\dfrac{n s}{z}$ (người thứ $j$: $\dfrac{j s}{z}$) | $\dfrac{n s}{z}$ |
| croc 1-1 song song | $\dfrac{s}{z}$ | $\max\left(\dfrac{n s}{x}, \dfrac{n s}{y}\right)$ |
| multi-send | $\dfrac{s}{z}$ | $\max\left(\dfrac{s}{z}, \dfrac{n s}{y}\right)$ |

Trong C2, multi-send so với croc song song:

| Điều kiện | croc 1-1 song song | multi-send | Ai nhanh hơn |
|---|---|---|---|
| $x < y$ (người gửi yếu hơn relay) | $\dfrac{n s}{x}$ | $\max\left(\dfrac{s}{z}, \dfrac{n s}{y}\right)$ | **multi-send** |
| $y \le x$ (relay yếu hơn người gửi) | $\dfrac{n s}{y}$ | $\dfrac{n s}{y}$ | bằng nhau |

Ví dụ $n = 10$, $s = 1$ GB, $z = 10$ Mbit/s:

| Cách gửi | C1: $x = 200$, $y = 1\,000$ | C2: $x = 50$, $y = 1\,000$ | C2: $x = 200$, $y = 50$ |
|---|---|---|---|
| croc 1-1 lần lượt (người cuối) | 8 000 s | 8 000 s | 8 000 s |
| croc 1-1 song song | 800 s | 1 600 s | 1 600 s |
| multi-send | 800 s | **800 s** | 1 600 s |

**Kết luận C:** với ít người nhận, croc song song và multi-send bằng nhau (ai cũng chạy hết tốc độ
của mình). Với nhiều người nhận, multi-send chỉ thắng khi người gửi yếu hơn relay ($x < y$).

## 6. Lượt đo của nhóm nằm ở đâu

Số đo trên Azure (Mbit/s): $x \approx 283$ (`iperf3` của người gửi), $y \approx 45$–$70$ (tổng
Network Out lúc $n = 3$), $z \approx 32$–$45$ (suy ra từ croc 1-1; chưa đo `iperf3` của người
nhận). Vậy $z < y < x$ và $n z \approx 120 > y$: **trường hợp C2 với $y \le x$**.

Với $n = 3$, $s = 300$ MiB (2 517 Mbit), $x = 283$, $y = 60$, $z = 40$:

| Cách gửi | Công thức | Dự đoán | Đo thật |
|---|---|---|---|
| croc 1-1 lần lượt | $\dfrac{n s}{z}$ | 189 s (người đầu 63 s) | mỗi lượt 55–78 s, ước tính 3 lượt ≈ 186 s |
| croc 1-1 song song | $\dfrac{n s}{y}$ | 126 s | chưa đo |
| multi-send | $\dfrac{n s}{y}$ | 126 s | 111–175 s |

Mô hình khớp với số đo: multi-send chỉ nhanh hơn gửi lần lượt khoảng $\dfrac{y}{z} \approx 1.1$–$1.7$
lần, và theo mô hình thì ngang croc song song. Lý do là nhóm đo ở đúng vùng multi-send ít lợi nhất:
người gửi rất mạnh ($x$ lớn) còn đường relay Singapore → Việt Nam yếu ($y$ nhỏ).

Muốn thấy lợi thế (trường hợp A) cần ngược lại: giới hạn đường lên của người gửi (ví dụ 20 Mbit/s
bằng `tc` hay phát 4G), và relay có đường tốt tới người nhận (VPS trong nước). Khi đó mô hình dự
đoán multi-send nhanh hơn croc song song khoảng $\min\left(n, \dfrac{y}{x}\right)$ lần.

## 7. Tóm tắt

| Chỗ nghẽn | multi-send so với croc 1-1 lần lượt | multi-send so với croc 1-1 song song |
|---|---|---|
| A: $x$ (người gửi) | nhanh hơn $\min\left(n, \dfrac{y}{x}\right)$ lần | nhanh hơn $\min\left(n, \dfrac{y}{x}\right)$ lần |
| B: $y$ (đường relay) | người cuối bằng nhau; trung bình kém hơn | bằng nhau |
| C1: $z$, ít người nhận | nhanh hơn $n$ lần | bằng nhau |
| C2: $z$, nhiều người nhận, $x < y$ | nhanh hơn | nhanh hơn |
| C2: $z$, nhiều người nhận, $y \le x$ | nhanh hơn $\dfrac{y}{z}$ lần | bằng nhau |

Khi các người nhận như nhau, multi-send **không chậm hơn** croc 1-1 song song trong mọi trường
hợp (khi cả hai cùng đi qua relay), và người gửi chỉ tải lên $s$ thay vì $n s$. Khi người nhận
khác nhau, multi-send hiện tại có thể chậm hơn với người nhận nhanh, vì cả phòng theo người chậm
nhất (mục 2). Nó **thắng** khi đường lên của người gửi là chỗ
nghẽn và relay có đường ra tốt hơn ($x < y$).

Đánh đổi thật sự (không phải tiền server, vì relay gửi ra $n s$ ở mọi cách):

| Đánh đổi | Ảnh hưởng | Cách giảm |
|---|---|---|
| Cả phòng theo người nhận chậm nhất | $z$ trong công thức là $\min_i z_i$ | đệm đĩa (mục 8) |
| Không đi thẳng P2P được | croc 1-1 bỏ được $y$, multi-send thì không | chuyển người nhận sang croc 1-1 khi hub chậm (mục 8); sau này: chuỗi/cây chuyển tiếp giữa người nhận |
| Người gửi phải ở lại tới người cuối | như croc 1-1 song song | (cần người gửi để xác thực và nhận kết quả) |

## 8. Sau kế hoạch mới ([`plan-v2.md`](plan-v2.md))

Kế hoạch thêm 3 thứ, cùng một điều kiện chung: **người gửi vẫn online**. Phòng sống theo kết nối của
người gửi; người gửi thoát thì phòng đóng và dữ liệu trên đĩa relay bị xóa ngay.

| Thay đổi | Làm gì | Bỏ được số hạng nào |
|---|---|---|
| Đệm đĩa trên relay | Hub ghi bản mã lên đĩa; mỗi người nhận đọc theo tốc độ của mình | $\min_i z_i$ thành $z_i$ (hết đi theo người chậm nhất) |
| Chuyển sang croc 1-1 | Hub báo tốc độ đo được; nếu hub cho người $i$ chậm hơn rõ so với $\dfrac{x}{n}$, người gửi chuyển người đó sang croc 1-1 (LAN → đi thẳng → relay) | $\dfrac{n s}{y}$, cho người nhận đi thẳng được |
| Nối lại | Chạy lại `croc --multi CODE` vào cùng thư mục: tiếp tục từ file dở, bất kể lần trước đi đường nào | Không đổi công thức; người rớt mạng không phải tải lại từ đầu |

Chọn đường chỉ một lần cho mỗi người nhận, sau khoảng 10 s đo thử, và có thể ép bằng
`--route hub|direct`.

### 8.1 Công thức mới

Với mỗi người nhận, cách mới lấy đường tốt hơn trong hai đường (cộng thêm vài giây đo thử):

$$t_i \approx \min\big(t_i^{\text{hub}},\ t_i^{\text{1-1}}\big)$$

| Đường | Người nhận $i$ xong lúc (mọi người như nhau) |
|---|---|
| Hub có đệm đĩa | $\max\left(\dfrac{s}{x}, \dfrac{n s}{y}, \dfrac{s}{z}\right)$ |
| croc 1-1 đi thẳng / LAN (khi mọi người đều chuyển) | $\max\left(\dfrac{n s}{x}, \dfrac{s}{z}\right)$ |
| croc 1-1 không đi thẳng được (vẫn qua relay) | $\max\left(\dfrac{n s}{x}, \dfrac{n s}{y}, \dfrac{s}{z}\right)$ ≥ hub, nên quy tắc không chọn |

### 8.2 So lại theo từng trường hợp

Cột "đi thẳng được" giả định người nhận nối thẳng được với người gửi; nếu không, cách mới bằng hub.

| Trường hợp | croc 1-1 lần lượt (người cuối) | croc 1-1 song song đi thẳng | multi-send hiện tại | Cách mới |
|---|---|---|---|---|
| A: $x$ nhỏ nhất | $\dfrac{n s}{x}$ | $\dfrac{n s}{x}$ | $\max\left(\dfrac{s}{x}, \dfrac{n s}{y}\right)$ | như hiện tại (hub thắng, không chuyển) |
| B: $y$ nhỏ nhất | $\dfrac{n s}{y}$ | $\max\left(\dfrac{n s}{x}, \dfrac{s}{z}\right)$ | $\dfrac{n s}{y}$ | $\max\left(\dfrac{n s}{x}, \dfrac{s}{z}\right)$ nếu đi thẳng được |
| C1: $z$, ít người | $\dfrac{n s}{z}$ | $\dfrac{s}{z}$ | $\dfrac{s}{z}$ | $\dfrac{s}{z}$ |
| C2: $z$, nhiều người, $x < y$ | $\dfrac{n s}{z}$ | $\dfrac{n s}{x}$ | $\max\left(\dfrac{s}{z}, \dfrac{n s}{y}\right)$ | như hiện tại |
| C2: $z$, nhiều người, $y \le x$ | $\dfrac{n s}{z}$ | $\max\left(\dfrac{n s}{x}, \dfrac{s}{z}\right)$ | $\dfrac{n s}{y}$ | $\max\left(\dfrac{n s}{x}, \dfrac{s}{z}\right)$ nếu đi thẳng được |

Lượt đo của nhóm (mục 6: $n = 3$, $s = 2\,517$ Mbit, $x = 283$, $y = 60$, $z = 40$) là dòng cuối:

| Cách gửi | Dự đoán |
|---|---|
| croc 1-1 lần lượt | 189 s |
| multi-send hiện tại | 126 s |
| Cách mới, nếu người nhận đi thẳng được | $\max(27, 63)$ = **63 s** |
| Cách mới, nếu không đi thẳng được | 126 s (vẫn ở hub) |

### 8.3 Người nhận khác nhau

Ví dụ $s = 300$ Mbit, $n = 3$, $x = 30$, relay mạnh, $z$ = 5, 50, 50 Mbit/s:

| Cách gửi | 2 người nhanh | Người chậm | Người gửi phải ở lại |
|---|---|---|---|
| croc 1-1 song song | 24 s | 60 s | 60 s |
| multi-send hiện tại | 60 s | 60 s | 60 s |
| Cách mới (đệm đĩa) | **10 s** | 60 s | 60 s (đường lên chỉ bận 10 s) |

Croc song song chia $x$ cho mọi người đang nhận, nên tổng tốc độ của cả nhóm không vượt quá $x$.
Với đệm đĩa, mỗi người nhận được tới $x$, nên cả nhóm có thể nhận tới $n x$.

### 8.4 So với gửi $n$ phòng croc 1-1 lần lượt

**Người nhận cuối không bao giờ xong muộn hơn.** So từng số hạng:

$$\max\left(\frac{s}{x}, \frac{n s}{y}, \frac{s}{z}\right) \le \max\left(\frac{n s}{x}, \frac{n s}{y}, \frac{n s}{z}\right) = \frac{n s}{\min(x, y, z)}$$

vì $\dfrac{s}{x} \le \dfrac{n s}{x}$ và $\dfrac{s}{z} \le \dfrac{n s}{z}$. Đường croc 1-1 song song cũng
không chậm hơn gửi lần lượt (cùng lập luận), nên chuyển đường chỉ có lợi thêm. Nhanh hơn tới $n$ lần
khi $x$ hay $z$ là chỗ nghẽn; bằng nhau khi relay là chỗ nghẽn và không ai đi thẳng được.

**Ngoại lệ duy nhất: thời gian trung bình** khi relay là chỗ nghẽn và không ai đi thẳng được (trường
hợp B). Gửi lần lượt cho mỗi người cả đường relay theo lượt: trung bình $\dfrac{n + 1}{2} \cdot
\dfrac{s}{y}$, còn cách mới cho mọi người xong cùng lúc $\dfrac{n s}{y}$ (ví dụ mục 4: 880 s so với
1 600 s).

Ngoài tốc độ, cách mới luôn hơn: người gửi tải lên $s$ thay vì $n s$, một code cho cả nhóm, một lệnh,
một danh sách duyệt và một báo cáo cuối ai đã nhận đủ.

### 8.5 Cái giá

- Relay cần chỗ trên đĩa cho mỗi phòng (giới hạn mỗi phòng và tổng, giữ lại một phần đĩa trống). Trên
  Azure B1s dùng ổ tạm 4 GiB `/mnt`, đủ cho demo 1–2 GB.
- Người gửi phải online tới người cuối (như croc song song).
- Người nhận đi đường croc 1-1 thấy IP của người gửi; đường hub thì không.
- Thêm độ phức tạp: hai đường dữ liệu, quy tắc chọn đường, tệp trạng thái để nối lại.
