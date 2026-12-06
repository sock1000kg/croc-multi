package croc

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A sender that vanishes mid-transfer for good must not leave its receiver
// waiting forever: the receiver gives up once the reconnect wait expires,
// with an error that says the transfer can be resumed.
func TestReceiverGivesUpWhenSenderNeverReturns(t *testing.T) {
	tempFile, cleanup := createTestFile(t, 2*1024*1024)
	defer cleanup()
	receivedFile := filepath.Base(tempFile)
	defer os.Remove(receivedFile)

	controlPort, stopRelay := startReconnectRelay(t)
	defer stopRelay()

	secret := fmt.Sprintf("gone-%d-%d", time.Now().UnixNano(), rand.Intn(10000))
	opts := Options{
		SharedSecret:   secret,
		Debug:          true,
		RelayAddress:   "127.0.0.1:" + controlPort,
		RelayPassword:  "pass123",
		NoPrompt:       true,
		DisableLocal:   true,
		Curve:          "siec",
		Overwrite:      true,
		NoCompress:     true,
		NoMultiplexing: true,
	}
	senderOpts := opts
	senderOpts.IsSender = true
	senderOpts.ThrottleUpload = "512K"
	sender, err := newTestClient(senderOpts)
	if err != nil {
		t.Fatalf("create sender: %v", err)
	}
	receiver, err := newTestClient(opts)
	if err != nil {
		t.Fatalf("create receiver: %v", err)
	}
	receiver.reconnectPeerTimeoutOverride = 2 * time.Second

	filesInfo, emptyFolders, totalNumberFolders, err := GetFilesInfo([]string{tempFile}, false, false, []string{})
	if err != nil {
		t.Fatalf("get file info: %v", err)
	}
	go func() { _ = sender.Send(filesInfo, emptyFolders, totalNumberFolders) }()
	recvErr := make(chan error, 1)
	go func() {
		if err := waitHashed(sender); err != nil {
			recvErr <- err
			return
		}
		recvErr <- receiver.Receive()
	}()

	// The sender dies mid-transfer: it stops and its connections drop, so it
	// never takes part in a reconnect.
	if !waitForReconnectCondition(5*time.Second, func() bool {
		return sender.lifecycleSnapshot().FileTransferred && sender.connection(0) != nil
	}) {
		t.Fatal("transfer did not start")
	}
	time.Sleep(150 * time.Millisecond)
	sender.stop.Cancel()
	for _, conn := range sender.connectionsSnapshot() {
		if conn != nil {
			conn.Close()
		}
	}

	select {
	case err := <-recvErr:
		if err == nil {
			t.Fatal("receiver succeeded without its sender")
		}
		if !strings.Contains(err.Error(), "resume") {
			t.Fatalf("error should say the transfer can be resumed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("receiver still waiting for a sender that is gone")
	}
}
