package croc

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/tcp"
)

// A receiver that gave up waiting leaves the relay room occupied for a
// second or so. A sender joining in that window is paired with the departed
// peer and used to fail at once with EOF. It must join again and finish the
// transfer with the receiver that comes next.
func TestSenderRejoinsAfterStalePairing(t *testing.T) {
	relay := startTestRelay(t, 2)
	testRoot := t.TempDir()
	sourcePath := filepath.Join(testRoot, "stale.bin")
	receiveDir := filepath.Join(testRoot, "receive")
	if err := os.MkdirAll(receiveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("stale pairing\n"), 4096)
	if err := os.WriteFile(sourcePath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(receiveDir)

	options := Options{
		SharedSecret:     "stale-pairing-room",
		RelayAddress:     relay.address,
		RelayPorts:       append([]string(nil), relay.dataPorts...),
		RelayPassword:    "pass123",
		NoPrompt:         true,
		DisableLocal:     true,
		Curve:            "p256",
		Overwrite:        true,
		DisableClipboard: true,
	}
	senderOptions := options
	senderOptions.IsSender = true
	sender, err := newTestClient(senderOptions)
	if err != nil {
		t.Fatal(err)
	}
	receiverOptions := options
	receiverOptions.RelayPorts = nil
	receiver, err := newTestClient(receiverOptions)
	if err != nil {
		t.Fatal(err)
	}
	files, folders, folderCount, err := GetFilesInfo([]string{sourcePath}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	// A peer that waited in the room and left: the relay only notices on
	// its next check, about a second later.
	gone, _, _, err := tcp.ConnectToTCPServer(relay.address, "pass123", sender.Options.RoomName)
	if err != nil {
		t.Fatal(err)
	}
	gone.Close()

	errCh := make(chan error, 2)
	go func() { errCh <- sender.Send(files, folders, folderCount) }()
	time.Sleep(2 * time.Second) // well past the stale pairing
	go func() { errCh <- receiver.Receive() }()
	waitForTransferResults(t, errCh, 2, 30*time.Second, sender, receiver)

	received, err := os.ReadFile(filepath.Join(receiveDir, filepath.Base(sourcePath)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, payload) {
		t.Fatal("the file changed on its way")
	}
}
