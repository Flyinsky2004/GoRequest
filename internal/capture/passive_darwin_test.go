//go:build darwin

package capture

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func macTestBPFRecord(sec, usec int32, hdrlen, caplen, datalen int, payload []byte) []byte {
	rec := make([]byte, macBPFWordAlign(int64(hdrlen+caplen)))
	binary.LittleEndian.PutUint32(rec[0:], uint32(sec))
	binary.LittleEndian.PutUint32(rec[4:], uint32(usec))
	binary.LittleEndian.PutUint32(rec[8:], uint32(caplen))
	binary.LittleEndian.PutUint32(rec[12:], uint32(datalen))
	binary.LittleEndian.PutUint16(rec[16:], uint16(hdrlen))
	copy(rec[hdrlen:], payload)
	return rec
}

func TestMacBPFEthernetBatchReachesSession(t *testing.T) {
	// XNU aligns the IP header: 18 bytes of BPF + 14 bytes of Ethernet.
	// Keep the fixture independent of the parser's minimum header size.
	const local, peer = "192.0.2.10", "192.0.2.20"
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	r := newPassiveRunner(s, []netip.Addr{netip.MustParseAddr(local)}, netip.Addr{}, false)
	defer r.close()

	up := gr61BuildFrame(t, UDP, local, peer, 51000, 53, 0, []byte("q"))
	down := gr61BuildFrame(t, UDP, peer, local, 53, 51000, 0, []byte("reply"))
	// The first record needs inter-record padding. The last one ends at caplen.
	buf := append(macTestBPFRecord(10, 20, 18, len(up), len(up), up),
		macTestBPFRecord(11, 21, 18, len(down), len(down), down)[:18+len(down)]...)
	frames, skipped := macDrainBPFRecords(buf, r.handleFrame)
	if frames != 2 || skipped != 0 {
		t.Fatalf("frames=%d skipped=%d", frames, skipped)
	}
	flows := s.Snapshot().ActiveFlows
	if len(flows) != 1 || flows[0].UpBytes != 1 || flows[0].DownBytes != 5 {
		t.Fatalf("expected one bidirectional UDP flow, got %+v", flows)
	}
	packets := s.Packets(flows[0].ID)
	if len(packets) != 2 || packets[0].Direction != DirUp || packets[1].Direction != DirDown ||
		!bytes.Equal(packets[0].Raw, up[14:]) || !bytes.Equal(packets[1].Raw, down[14:]) {
		t.Fatalf("unexpected packets: %+v", packets)
	}
}

func TestMacBPFRecordParsing(t *testing.T) {
	frame1 := []byte{0, 1, 2, 3, 4, 5, 0, 1, 2, 3, 4, 5, 0x08, 0x00}
	frame2 := append(append([]byte(nil), frame1...), 0x45)
	buf := append(macTestBPFRecord(10, 20, 20, len(frame1), len(frame1), frame1),
		macTestBPFRecord(11, 21, 20, len(frame2), len(frame2), frame2)...)

	var got [][]byte
	var stamps []time.Time
	frames, skipped := macDrainBPFRecords(buf, func(frame []byte, ts time.Time) {
		got = append(got, append([]byte(nil), frame...))
		stamps = append(stamps, ts)
	})
	if frames != 2 || skipped != 0 {
		t.Fatalf("frames=%d skipped=%d", frames, skipped)
	}
	if !bytes.Equal(got[0], frame1) || !bytes.Equal(got[1], frame2) {
		t.Fatalf("captured bytes changed: %x %x", got[0], got[1])
	}
	if len(got[1]) != len(frame2) {
		t.Fatalf("record padding leaked into frame: %d bytes", len(got[1]))
	}
	if !stamps[0].Equal(time.Unix(10, 20000)) || !stamps[1].Equal(time.Unix(11, 21000)) {
		t.Fatalf("unexpected kernel timestamps: %v %v", stamps[0], stamps[1])
	}

	// A valid record followed by a malformed one stops parsing and counts
	// the malformed tail.
	bad := macTestBPFRecord(12, 22, 20, len(frame1), len(frame1), frame1)
	binary.LittleEndian.PutUint16(bad[16:], 17)
	frames, skipped = macDrainBPFRecords(append(macTestBPFRecord(10, 20, 20, len(frame1), len(frame1), frame1), bad...), func([]byte, time.Time) {})
	if frames != 1 || skipped != 1 {
		t.Fatalf("malformed header: frames=%d skipped=%d", frames, skipped)
	}

	// Captured bytes beyond the buffer are truncated, never emitted.
	truncated := macTestBPFRecord(10, 20, 20, len(frame1), len(frame1), frame1)
	if frames, skipped := macDrainBPFRecords(truncated[:len(truncated)-6], func([]byte, time.Time) {}); frames != 0 || skipped != 1 {
		t.Fatalf("truncated frame: frames=%d skipped=%d", frames, skipped)
	}

	// caplen may not exceed datalen.
	overlong := macTestBPFRecord(10, 20, 20, len(frame1), len(frame1), frame1)
	binary.LittleEndian.PutUint32(overlong[12:], uint32(len(frame1)-1))
	if frames, skipped := macDrainBPFRecords(overlong, func([]byte, time.Time) {}); frames != 0 || skipped != 1 {
		t.Fatalf("caplen>datalen: frames=%d skipped=%d", frames, skipped)
	}

	// A snapshot-truncated record (caplen < datalen) is not a complete
	// Ethernet frame: it is skipped, and the complete record that follows is
	// still delivered.
	truncatedCapture := macTestBPFRecord(10, 20, 20, len(frame1), len(frame1)+46, frame1)
	follow := macTestBPFRecord(11, 21, 20, len(frame2), len(frame2), frame2)
	var survivor []byte
	frames, skipped = macDrainBPFRecords(append(truncatedCapture, follow...), func(frame []byte, _ time.Time) {
		survivor = append([]byte(nil), frame...)
	})
	if frames != 1 || skipped != 1 || !bytes.Equal(survivor, frame2) {
		t.Fatalf("truncated capture: frames=%d skipped=%d survivor=%x", frames, skipped, survivor)
	}

	// Invalid timestamps and short non-Ethernet captures are skipped but
	// parsing continues with the following record.
	short := frame1[:13]
	invalid := append(macTestBPFRecord(10, 1_000_000, 20, len(frame1), len(frame1), frame1),
		macTestBPFRecord(11, 21, 20, len(short), len(short), short)...)
	invalid = append(invalid, macTestBPFRecord(12, 22, 20, len(frame2), len(frame2), frame2)...)
	var after int
	frames, skipped = macDrainBPFRecords(invalid, func(frame []byte, _ time.Time) {
		after++
		if !bytes.Equal(frame, frame2) {
			t.Fatalf("unexpected surviving frame: %x", frame)
		}
	})
	if frames != 1 || skipped != 2 || after != 1 {
		t.Fatalf("malformed timestamps/frames: frames=%d skipped=%d after=%d", frames, skipped, after)
	}

	// Tail bytes shorter than a header are alignment junk, not a record.
	if frames, skipped := macDrainBPFRecords(make([]byte, macBPFRecordHeader-1), func([]byte, time.Time) {}); frames != 0 || skipped != 0 {
		t.Fatalf("short tail counted: frames=%d skipped=%d", frames, skipped)
	}
}

func TestPassiveServiceLifecycle(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	emitted := make(chan []byte, 4)
	svc := newPassiveService(pair[0], 4096, func(frame []byte, _ time.Time) {
		emitted <- append([]byte(nil), frame...)
	})
	done := make(chan error, 1)
	go func() { done <- svc.Serve(context.Background()) }()

	frame := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 0x08, 0x00}
	if n, err := unix.Write(pair[1], macTestBPFRecord(20, 30, 20, len(frame), len(frame), frame)); err != nil || n <= 0 {
		t.Fatalf("queue frame: %d %v", n, err)
	}
	select {
	case got := <-emitted:
		if !bytes.Equal(got, frame) {
			t.Fatalf("unexpected frame: %x", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("frame was not emitted")
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v after close", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serve did not stop after close")
	}
	select {
	case extra := <-emitted:
		t.Fatalf("emit after close: %x", extra)
	default:
	}
}

func TestPassiveServiceCloseBeforeServe(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	svc := newPassiveService(pair[0], 64, func([]byte, time.Time) { t.Error("emit after close") })
	if err := svc.Close(); err != nil {
		t.Fatalf("close before serve: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	var one [1]byte
	if n, err := unix.Read(pair[1], one[:]); n != 0 || err != nil {
		t.Fatalf("descriptor not closed: %d %v", n, err)
	}
	if err := svc.Serve(context.Background()); err != nil {
		t.Fatalf("serve after close: %v", err)
	}
}

func TestMacBPFReplyStatus(t *testing.T) {
	for code, want := range map[byte]error{
		70: ErrPermission, 71: ErrConflict, 72: ErrDeviceUnavailable, 73: ErrComponent,
		1: ErrComponent, 255: ErrComponent,
	} {
		if fd, err := macDecodeBPFReply([]byte{code}, -1, 7); fd != -1 || err != want {
			t.Fatalf("BPF status %d returned %v", code, err)
		}
	}
	for _, bad := range [][]byte{
		{2, 0, 0, 0, 7, 0, 8, 0, 0},
		{1, 0, 0, 0, 7, 0, 8, 0, 0},
		{2, 0, 0, 0, 8, 0, 8, 0, 0},
		{2, 0, 0, 0, 7, 0, 8, 0},
		{2, 0, 0, 0, 7, 0, 8, 0, 0, 0},
	} {
		if fd, err := macDecodeBPFReply(bad, -1, 7); fd != -1 || err != ErrComponent {
			t.Fatalf("accepted %x: %d %v", bad, fd, err)
		}
	}
}

func TestMacDecodeReplyRejectsBPFShape(t *testing.T) {
	pair, err := macSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	// A full 9-byte BPF reply must not pass the utun decoder. It closes the
	// descriptor on the way out.
	if fd, _, err := macDecodeReply([]byte{2, 0, 0, 0, 7, 0, 8, 0, 0}, pair[0]); fd != -1 || err != ErrComponent {
		t.Fatalf("utun decoder accepted BPF reply: %d %v", fd, err)
	}
	var one [1]byte
	if n, _, _, _, err := unix.Recvmsg(pair[1], one[:], nil, unix.MSG_DONTWAIT); err != nil || n != 0 {
		t.Fatalf("rejected descriptor left open: %d %v", n, err)
	}
}

func TestMacDecodeBPFReplyClosesDescriptor(t *testing.T) {
	pair, err := macSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	// A plain socket is not the BPF character device.
	if fd, err := macDecodeBPFReply([]byte{2, 0, 0, 0, 7, 0, 8, 0, 0}, pair[0], 7); fd != -1 || err != ErrComponent {
		t.Fatalf("socket accepted as BPF descriptor: %d %v", fd, err)
	}
	var one [1]byte
	if n, _, _, _, err := unix.Recvmsg(pair[1], one[:], nil, unix.MSG_DONTWAIT); err != nil || n != 0 {
		t.Fatalf("descriptor not closed: %d %v", n, err)
	}
}

func TestMacBPFRequestFrame(t *testing.T) {
	nonce := [16]byte([]byte("0123456789abcdef"))
	frame := macDaemonRequestFrame(macAuthSpec{passive: true, passiveIndex: 3}, nonce)
	if len(frame) != 24 || string(frame[:4]) != "GRB1" ||
		string(frame[4:8]) != "\x00\x00\x00\x03" || string(frame[8:]) != string(nonce[:]) {
		t.Fatalf("unexpected GRB1 frame: %x", frame)
	}
}

func TestOpenPassiveSourceRejectsInvalidArguments(t *testing.T) {
	ctx := context.Background()
	emit := func([]byte, time.Time) {}
	over := macBPFMaxIndex
	over++ // first index the helper would reject after uint32 truncation risk
	for _, index := range []int{0, -1, over} {
		if _, err := openPassiveSource(ctx, index, emit); err != ErrComponent {
			t.Fatalf("index %d returned %v", index, err)
		}
	}
	if _, err := openPassiveSource(ctx, 1, nil); err != ErrComponent {
		t.Fatalf("nil emit returned %v", err)
	}
}
