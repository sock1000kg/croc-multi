package multiwire

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"
)

func TestJoinRoundTrip(t *testing.T) {
	j, err := ParseJoin(JoinSenderPayload(7, 314572800))
	if err != nil || j != (Join{Version: Version, Role: RoleSender, MaxReceivers: 7, TotalSize: 314572800}) {
		t.Fatalf("sender: %+v %v", j, err)
	}
	j, err = ParseJoin(JoinReceiverPayload())
	if err != nil || j != (Join{Version: Version, Role: RoleReceiver}) {
		t.Fatalf("receiver: %+v %v", j, err)
	}
	// Wrong version parses, so the hub can answer bad-version.
	if j, err = ParseJoin([]byte{Version + 1, 9, 9}); err != nil || j.Version != Version+1 {
		t.Fatalf("other version: %+v %v", j, err)
	}
	for _, bad := range [][]byte{
		nil, {Version},
		{Version, byte(RoleSender), 3},   // old 3-byte sender JOIN
		append(JoinReceiverPayload(), 0), // receiver with extra bytes
		{Version, 9},                     // unknown role
		append([]byte{Version, byte(RoleSender), 1}, 0, 0, 0, 0, 0, 0, 0, 0x80), // size > MaxInt64
	} {
		if _, err := ParseJoin(bad); err == nil {
			t.Errorf("ParseJoin(% x) accepted", bad)
		}
	}
}

func TestStartStopRoundTrip(t *testing.T) {
	id, k, err := ParseStart(StartPayload(513, 1<<40+5))
	if err != nil || id != 513 || k != 1<<40+5 {
		t.Fatalf("start: %d %d %v", id, k, err)
	}
	if id, err = ParseStop(StopPayload(9)); err != nil || id != 9 {
		t.Fatalf("stop: %d %v", id, err)
	}
	if _, _, err = ParseStart([]byte{1, 2, 3}); err == nil {
		t.Fatal("short START accepted")
	}
	if _, err = ParseStop([]byte{1}); err == nil {
		t.Fatal("short STOP accepted")
	}
}

func TestStatsRoundTripAndBytes(t *testing.T) {
	s := Stats{Ingest: 1000, Delivered: map[uint16]uint64{3: 30, 2: 20}}
	b, err := EncodeStats(s)
	if err != nil {
		t.Fatal(err)
	}
	// Fixed bytes: ingest, count, then members in ID order (contracts.md §2.1).
	want := "e803000000000000" + "02" + "0200" + "1400000000000000" + "0300" + "1e00000000000000"
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("STATS bytes\n got %s\nwant %s", got, want)
	}
	back, err := ParseStats(b)
	if err != nil || !reflect.DeepEqual(back, s) {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	if _, err := ParseStats(b[:len(b)-1]); err == nil {
		t.Fatal("truncated STATS accepted")
	}
	empty, _ := EncodeStats(Stats{Ingest: 5})
	if back, err = ParseStats(empty); err != nil || back.Ingest != 5 || len(back.Delivered) != 0 {
		t.Fatalf("empty: %+v %v", back, err)
	}
}

func TestRecordIndex(t *testing.T) {
	const c = ChunkSize
	// file 0: 2.5 chunks → 3 chunk records + end = 4 records (0..3)
	// file 1: empty      → end only                 (4)
	// file 2: 1 chunk    → 1 chunk + end            (5, 6)
	// all-end                                      (7)
	sizes := []int64{2*c + c/2, 0, c}
	for _, tc := range []struct {
		file   int
		offset int64
		want   uint64
	}{
		{0, 0, 0}, {0, c, 1}, {0, 2 * c, 2}, {0, 2*c + c/2, 3},
		{1, 0, 4},
		{2, 0, 5}, {2, c, 6},
		{3, 0, 7},
	} {
		got, err := RecordIndex(sizes, tc.file, tc.offset)
		if err != nil || got != tc.want {
			t.Errorf("RecordIndex(file %d, offset %d) = %d, %v; want %d", tc.file, tc.offset, got, err, tc.want)
		}
	}
	for _, bad := range []struct {
		file   int
		offset int64
	}{{-1, 0}, {4, 0}, {0, 1}, {0, 3 * c}, {0, -c}, {3, c}} {
		if _, err := RecordIndex(sizes, bad.file, bad.offset); err == nil {
			t.Errorf("RecordIndex(file %d, offset %d) accepted", bad.file, bad.offset)
		}
	}
}

func TestControlJSON(t *testing.T) {
	n, ok := int64(42), true
	m := Control{Type: ControlDone, Bytes: &n, OK: &ok, Token: []byte{1, 2}}
	b, _ := json.Marshal(m)
	if !bytes.Equal(b, []byte(`{"t":"done","bytes":42,"ok":true,"token":"AQI="}`)) {
		t.Fatalf("done JSON: %s", b)
	}
	r := Control{Type: ControlReady, ReceiverID: "ab", Resume: []FileResume{{Idx: 1, FirstGap: 2 * ChunkSize}}}
	b, _ = json.Marshal(r)
	var back Control
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back, r) {
		t.Fatalf("ready round trip: %s → %+v %v", b, back, err)
	}
	// "hub" carries no fields (contracts.md §3, D25).
	if b, _ = json.Marshal(Control{Type: ControlHub}); !bytes.Equal(b, []byte(`{"t":"hub"}`)) {
		t.Fatalf("hub JSON: %s", b)
	}
}
