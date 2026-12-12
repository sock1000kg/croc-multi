package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// index.html reads croc's human-readable output with regular expressions.
// This test lists the wording those expressions depend on, so rewording one
// of these messages in croc fails here instead of silently breaking the UI.
// When it fails, change the matching parser in index.html (parseSend,
// parseRecv, errText or approveHTML) along with the message.
var crocMessages = map[string][]string{
	"src/cli/multi_ui.go": {
		"Bắt đầu gửi %s cho %d người nhận",
		"[%d] %s đã vào, đang xác thực",
		"[%d] %s bị loại: %s",
		"[%d] %s sẵn sàng (%d/%d)",
		"[%d] %s chuyển sang %s ở %s%s",
		"[%d] %s nhận qua %s%s",
		"[%d] %s xong qua %s: %s trong %.2f s (%.1f Mbit/s)",
		"[%d] %s rời đi trước khi sẵn sàng",
		"[%d] %s %s ở %s",
		"[%d] %s xong",
		"[%d] %s lỗi",
		"[%d] %s mất kết nối",
		"[%d] %s chờ bắt đầu",
		"[%d] %s %s %s %.1f MB/s",
		`" | "`,
		`" | đã tải lên"`,
		"Tóm tắt: ",
		"bench: role=send-peer id=%d name=%s route=%s path=%s bytes=%d seconds=%.2f mbps=%.1f result=%s",
		"bench: role=send n=%d done=%d bytes=%d uploaded=%d ratio=%.3f seconds=%.2f mbps=%.1f",
	},
	"src/cli/multi.go": {
		"%s: %.0f%% (%d / %d bytes)",
		"CROC_PROGRESS_EVERY",
	},
	"src/multisend/approve.go": {
		"Cho %q (%s) nhận file? (y/N)",
	},
	"src/multirecv/client.go": {
		"Đang chờ người gửi",
		"Đã gặp người gửi",
		"Đã vào phòng",
		`"Nối tiếp: đã có sẵn " + formatBytes(stats.Resumed) + " từ lần trước"`,
		"Đã nhận xong qua croc 1-1",
		"Đã nhận %s trong %.2f s (%.1f Mbit/s)",
		"Đã lưu: ",
		"bench: role=recv name=%s route=%s path=%s bytes=%d resumed=%d seconds=%.2f mbps=%.1f result=%s",
	},
	"src/multirecv/stream.go": {
		"Chuyển sang nhận qua croc 1-1",
		"croc 1-1 đi qua ",
		"Quay lại nhận qua hub",
		"session rejected: %s",
	},
	"src/multirecv/receive.go": {
		"destination already exists: %s",
	},
	"src/multihub/sender.go": {
		"file larger than this relay's buffer (%.1f GB)",
		"relay buffer is full",
		"relay buffer unavailable",
	},
}

func TestCrocMessagesTheUIReads(t *testing.T) {
	root := filepath.Join("..", "..")
	for file, want := range crocMessages {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		src := string(b)
		for _, m := range want {
			if !strings.Contains(src, m) {
				t.Errorf("%s no longer contains %q, which tools/multi-ui/index.html parses: update the parser there too", file, m)
			}
		}
	}
}
