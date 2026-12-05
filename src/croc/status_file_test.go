package croc

import (
	"crypto/rand"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The status file is what multi-send's route check reads (plan-v2 D25): after
// a transfer it must name the path croc used and count every byte sent. The
// receiver's count is what a multi-send receiver reports for its 1-1 run.

func TestStatusFileReportsRelayPathAndBytes(t *testing.T) {
	relay := startTestRelay(t, 4)
	src, size := statusTestFile(t)
	status := filepath.Join(t.TempDir(), "status.json")
	const secret = "status-file-relay-test"
	common := Options{
		SharedSecret:  secret,
		RelayAddress:  relay.address,
		RelayPassword: "pass123",
		NoPrompt:      true,
		DisableLocal:  true,
		Curve:         "siec",
		Overwrite:     true,
	}
	senderOpts := common
	senderOpts.IsSender = true
	senderOpts.RelayPorts = append([]string(nil), relay.allPorts...)
	senderOpts.StatusFile = status
	receiverOpts := common
	receiverOpts.StatusFile = filepath.Join(t.TempDir(), "receiver-status.json")

	runStatusTransfer(t, senderOpts, receiverOpts, src, nil)
	if got := readStatus(t, status); got != (Status{Path: StatusPathRelay, Bytes: size}) {
		t.Fatalf("status = %+v, want path %q and %d bytes", got, StatusPathRelay, size)
	}
	if got := readStatus(t, receiverOpts.StatusFile); got != (Status{Path: StatusPathRelay, Bytes: size}) {
		t.Fatalf("receiver status = %+v, want path %q and %d bytes", got, StatusPathRelay, size)
	}
}

func TestStatusFileReportsLANPath(t *testing.T) {
	src, size := statusTestFile(t)
	status := filepath.Join(t.TempDir(), "status.json")
	localPorts := freeConsecutiveTestPorts(t, 2)
	localAddress := net.JoinHostPort("127.0.0.1", localPorts[0])
	const secret = "8123-status-file-lan-test"
	senderOpts := Options{
		IsSender:      true,
		SharedSecret:  secret,
		RelayAddress:  localAddress,
		RelayPorts:    append([]string(nil), localPorts...),
		RelayPassword: "pass123",
		NoPrompt:      true,
		OnlyLocal:     true,
		Curve:         "ed25519",
		Overwrite:     true,
		StatusFile:    status,
	}
	receiverOpts := Options{
		SharedSecret:  secret,
		RelayAddress:  localAddress,
		IP:            localAddress,
		RelayPassword: "pass123",
		NoPrompt:      true,
		Curve:         "ed25519",
		Overwrite:     true,
	}

	runStatusTransfer(t, senderOpts, receiverOpts, src, localPorts)
	if got := readStatus(t, status); got != (Status{Path: StatusPathLAN, Bytes: size}) {
		t.Fatalf("status = %+v, want path %q and %d bytes", got, StatusPathLAN, size)
	}
}

// statusTestFile makes a random 256 KiB file to send.
func statusTestFile(t *testing.T) (path string, size int64) {
	t.Helper()
	b := make([]byte, 256<<10)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "status-test.bin")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, int64(len(b))
}

// runStatusTransfer sends src with senderOpts and receives it with
// receiverOpts into the working directory, as the other transfer tests do.
// waitPorts, when set, are the sender's local relay ports to wait for before
// the receiver starts.
func runStatusTransfer(t *testing.T, senderOpts, receiverOpts Options, src string, waitPorts []string) {
	t.Helper()
	t.Cleanup(func() { os.Remove(filepath.Base(src)) })
	sender, err := newTestClient(senderOpts)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := newTestClient(receiverOpts)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	go func() {
		filesInfo, emptyFolders, totalNumberFolders, err := GetFilesInfo([]string{src}, false, false, nil)
		if err != nil {
			results <- err
			return
		}
		results <- sender.Send(filesInfo, emptyFolders, totalNumberFolders)
	}()
	if waitPorts != nil {
		waitForRelayPorts(t, waitPorts)
	} else {
		time.Sleep(100 * time.Millisecond)
	}
	go func() { results <- receiver.Receive() }()
	waitForTransferResults(t, results, 2, 20*time.Second, sender, receiver)
}

func readStatus(t *testing.T, path string) Status {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("status file: %v", err)
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("status file %q: %v", b, err)
	}
	return s
}
