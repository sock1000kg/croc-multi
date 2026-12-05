package croc

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/tailcattransport"
)

// newDeadDataBundles returns a Tailcat bundle pair that sets up at once and
// then carries nothing, like a path whose MTU drops every data packet: the
// sender's writes block (nobody reads the other end) and the receiver's reads
// never return data.
func newDeadDataBundles(streams int) (sender, receiver *tailcatDataBundle) {
	var all []net.Conn
	senderConnections := make([]net.Conn, streams)
	receiverConnections := make([]net.Conn, streams)
	for i := range streams {
		var unread, unwritten net.Conn
		senderConnections[i], unread = net.Pipe()
		receiverConnections[i], unwritten = net.Pipe()
		all = append(all, senderConnections[i], unread, receiverConnections[i], unwritten)
	}
	closeAll := func() error {
		for _, conn := range all {
			_ = conn.Close()
		}
		return nil
	}
	newBundle := func(connections []net.Conn) *tailcatDataBundle {
		return &tailcatDataBundle{
			connections: connections,
			stats: func() tailcattransport.BundleStats {
				return tailcattransport.BundleStats{Path: "direct", StreamCount: streams}
			},
			cleanup: closeAll,
		}
	}
	return newBundle(senderConnections), newBundle(receiverConnections)
}

// A Tailcat path that sets up and then carries no data used to hang the
// transfer for good. The auto-transport sender must give it up after
// tailcatDataStallTimeout and finish over the relay, resuming the file.
func TestTailcatDataStallFallsBackToRelay(t *testing.T) {
	oldThreshold, oldStall := autoTailcatThresholdBytes, tailcatDataStallTimeout
	autoTailcatThresholdBytes, tailcatDataStallTimeout = 1, time.Second
	t.Cleanup(func() { autoTailcatThresholdBytes, tailcatDataStallTimeout = oldThreshold, oldStall })

	const streams = 2
	relay := startTestRelay(t, 4)
	listener := &fakeTailcatListener{offer: "dead-tailcat-offer"}
	bundles := make(chan *tailcatDataBundle, 1)
	listener.accept = func(ctx context.Context) (*tailcatDataBundle, error) {
		select {
		case bundle := <-bundles:
			return bundle, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	dials := 0
	provider := &fakeTailcatTransport{available: true}
	provider.listen = func(context.Context, []byte, tailcattransport.PathEvent) (tailcatDataListener, error) {
		return listener, nil
	}
	provider.dial = func(ctx context.Context, _ string, _ []byte, _ tailcattransport.PathEvent) (*tailcatDataBundle, error) {
		dials++
		sender, receiver := newDeadDataBundles(streams)
		select {
		case bundles <- sender:
			return receiver, nil
		case <-ctx.Done():
			_ = sender.Close()
			return nil, ctx.Err()
		}
	}

	testRoot := t.TempDir()
	sourcePath := filepath.Join(testRoot, "stalled.bin")
	receiveDir := filepath.Join(testRoot, "receive")
	if err := os.MkdirAll(receiveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 4<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sourcePath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(receiveDir)

	options := Options{
		SharedSecret:     "tailcat-data-stall",
		RelayAddress:     relay.address,
		RelayPorts:       append([]string(nil), relay.dataPorts...),
		RelayPassword:    "pass123",
		NoPrompt:         true,
		DisableLocal:     true,
		Curve:            "p256",
		Overwrite:        true,
		Transport:        TransportAuto,
		DisableClipboard: true,
	}
	senderOptions := options
	senderOptions.IsSender = true
	sender, err := newClient(senderOptions, provider)
	if err != nil {
		t.Fatal(err)
	}
	receiverOptions := options
	receiverOptions.RelayPorts = nil
	receiver, err := newClient(receiverOptions, provider)
	if err != nil {
		t.Fatal(err)
	}
	files, folders, folderCount, err := GetFilesInfo([]string{sourcePath}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 2)
	go func() { errCh <- sender.Send(files, folders, folderCount) }()
	time.Sleep(100 * time.Millisecond)
	go func() { errCh <- receiver.Receive() }()
	waitForTransferResults(t, errCh, 2, 30*time.Second, sender, receiver)

	received, err := os.ReadFile(filepath.Join(receiveDir, filepath.Base(sourcePath)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, payload) {
		t.Fatal("the file changed on its way")
	}
	if !sender.tailcatStalled.Load() {
		t.Fatal("the sender never gave Tailcat up")
	}
	if dials != 1 {
		t.Fatalf("Tailcat dialled %d times; after the stall the reconnect must not offer it again", dials)
	}
	if got := sender.selectedDataTransport.Load(); got == selectedTransportTailcat {
		t.Fatalf("the transfer finished on Tailcat (transport %d), want the relay", got)
	}
}
