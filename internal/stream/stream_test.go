package stream

import (
	"strings"
	"sync"
	"testing"

	"gorequest/internal/core"
)

func requireSequences(t *testing.T, events []Event, want ...uint64) {
	t.Helper()
	if len(events) != len(want) {
		t.Fatalf("got %d events, want sequences %v", len(events), want)
	}
	for i, seq := range want {
		if events[i].Seq != seq {
			t.Fatalf("event %d has seq %d, want %d", i, events[i].Seq, seq)
		}
	}
}

func TestFirstEventsAndCursors(t *testing.T) {
	for name, log := range map[string]*Log{
		"zero": {},
		"new": NewLog(Options{Capacity: 2, Redact: func(s string) string {
			return strings.ReplaceAll(s, "sample", "***")
		}}),
	} {
		t.Run(name, func(t *testing.T) {
			requireSequences(t, log.Snapshot())
			if log.Latest() != 0 || log.LastOverflow() != 0 {
				t.Fatal("nonzero empty cursor or overflow")
			}
			first := log.Append(Event{Seq: 99, Summary: "sample", Reason: "sample", Payload: []byte("sample"), IsText: true})
			if first.Seq != 1 || log.Latest() != 1 || log.Stats().Retained != 1 {
				t.Fatalf("first seq=%d latest=%d stats=%+v", first.Seq, log.Latest(), log.Stats())
			}
			requireSequences(t, log.Snapshot(), 1)
			requireSequences(t, log.SnapshotSince(0), 1)
			requireSequences(t, log.SanitizedSince(0), 1)
			safe := log.SanitizedSnapshot()
			requireSequences(t, safe, 1)
			if name == "new" && (safe[0].Summary != "***" || safe[0].Reason != "***" || string(safe[0].Payload) != "***") {
				t.Fatal("first event was not sanitized")
			}
			if string(log.Snapshot()[0].Payload) != "sample" {
				t.Fatal("sanitizing modified the log")
			}
			cursor := log.Latest()
			second := log.Append(Event{Kind: KindInfo})
			if second.Seq != 2 || log.Latest() != 2 || log.LastOverflow() != 0 {
				t.Fatalf("second seq=%d latest=%d overflow=%d", second.Seq, log.Latest(), log.LastOverflow())
			}
			requireSequences(t, log.Snapshot(), 1, 2)
			requireSequences(t, log.SnapshotSince(cursor), 2)
			requireSequences(t, log.SanitizedSince(cursor), 2)
			requireSequences(t, log.SnapshotSince(log.Latest()))
			requireSequences(t, log.SanitizedSince(3))
		})
	}
}

func TestAppendAssignsSequenceAndBounds(t *testing.T) {
	log := NewLog(Options{StreamID: "s1", Capacity: 3, MaxPayloadBytes: 4})
	for i := 0; i < 5; i++ {
		log.Append(Event{Kind: KindInfo, Direction: DirNone, Summary: "e"})
	}
	stats := log.Stats()
	if stats.Appended != 5 || stats.Retained != 3 || stats.Overflowed != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if stats.Capacity != 3 {
		t.Fatalf("capacity = %d, want 3", stats.Capacity)
	}
	events := log.Snapshot()
	if len(events) != 3 {
		t.Fatalf("retained = %d, want 3", len(events))
	}
	requireSequences(t, events, 3, 4, 5)
	requireSequences(t, log.SnapshotSince(1), 3, 4, 5)
	requireSequences(t, log.SanitizedSnapshot(), 3, 4, 5)
	requireSequences(t, log.SanitizedSince(3), 4, 5)
	if log.LastOverflow() != 5 || log.Latest() != 5 {
		t.Fatalf("overflow=%d latest=%d", log.LastOverflow(), log.Latest())
	}
	if events[0].StreamID != "s1" {
		t.Fatalf("stream id = %q", events[0].StreamID)
	}
}

func TestPayloadTruncationKeepsOriginalLength(t *testing.T) {
	log := NewLog(Options{Capacity: 4, MaxPayloadBytes: 4})
	ev := log.Append(Event{Kind: KindSend, Payload: []byte("abcdefgh"), IsText: true})
	if !ev.Truncated || string(ev.Payload) != "abcd" || ev.PayloadLen != 8 {
		t.Fatalf("bound mismatch: %+v", ev)
	}
	if log.Stats().Truncated != 1 {
		t.Fatalf("truncated counter = %d", log.Stats().Truncated)
	}
}

func TestSensitivePayloadIsRedactedAtAppend(t *testing.T) {
	red := core.NewRedactor()
	red.RegisterSecret("hunter2")
	log := NewLog(Options{Capacity: 4, Redactor: red})
	ev := log.Append(Event{Kind: KindSend, Payload: []byte("token=hunter2"), IsText: true, Sensitive: true})
	if strings.Contains(string(ev.Payload), "hunter2") {
		t.Fatalf("secret leaked: %q", ev.Payload)
	}
	if ev.PayloadLen != len("token=hunter2") {
		t.Fatalf("payload len = %d", ev.PayloadLen)
	}
	if log.Stats().Sensitive != 1 {
		t.Fatalf("sensitive counter = %d", log.Stats().Sensitive)
	}
}

func TestCursorAndSubscriberDropsAreObservable(t *testing.T) {
	log := NewLog(Options{Capacity: 10})
	first := log.Append(Event{Kind: KindInfo, Summary: "a"})
	log.Append(Event{Kind: KindInfo, Summary: "b"})

	since := log.SnapshotSince(Cursor(first.Seq))
	if len(since) != 1 || since[0].Summary != "b" {
		t.Fatalf("SnapshotSince = %+v", since)
	}
	if log.Latest() != Cursor(2) {
		t.Fatalf("latest = %d", log.Latest())
	}

	ch := make(chan Event) // unbuffered: every delivery drops
	stop := log.Subscribe(ch)
	defer stop()
	log.Append(Event{Kind: KindInfo, Summary: "c"})
	if log.Stats().SubscriberDrops != 1 {
		t.Fatalf("subscriber drops = %d", log.Stats().SubscriberDrops)
	}
}

func TestSanitizedBoundsAndTruncationAccounting(t *testing.T) {
	log := NewLog(Options{MaxPayloadBytes: 2, Redact: func(s string) string {
		return strings.ReplaceAll(s, "x", "***")
	}})
	log.Append(Event{Payload: []byte("x"), IsText: true, Truncated: true})
	log.Append(Event{Payload: []byte{1}})
	log.Append(Event{Payload: []byte("abcd"), IsText: true})
	raw, safe := log.Snapshot(), log.SanitizedSnapshot()
	requireSequences(t, safe, 1, 2, 3)
	requireSequences(t, raw, 1, 2, 3)
	for i, want := range []string{"**", "**", "ab"} {
		if !safe[i].IsText || !safe[i].Truncated || string(safe[i].Payload) != want || safe[i].PayloadLen != raw[i].PayloadLen {
			t.Fatalf("unexpected sanitized event %d", i)
		}
	}
	if raw[0].Truncated || raw[1].Truncated || !raw[2].Truncated || log.Stats().Truncated != 1 {
		t.Fatalf("stale input or snapshot changed append accounting: %+v", log.Stats())
	}
}

func TestDuplicateRegistrationsStopIndependently(t *testing.T) {
	var log Log
	ch := make(chan Event, 4)
	first, second := log.Subscribe(ch), log.Subscribe(ch)
	log.Append(Event{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(second)
	}
	wg.Wait()
	log.Append(Event{})
	first()
	third := log.Subscribe(ch)
	first()
	second()
	log.Append(Event{})
	third()
	log.Append(Event{})
	if len(ch) != 4 || log.Stats().SubscriberDrops != 0 {
		t.Fatalf("queued=%d drops=%d", len(ch), log.Stats().SubscriberDrops)
	}
	requireSequences(t, []Event{<-ch, <-ch, <-ch, <-ch}, 1, 1, 2, 3)
}

func TestConcurrentAppendOrderedDeliveryAndStop(t *testing.T) {
	const writers, perWriter = 8, 64
	const total = writers * perWriter
	log := NewLog(Options{Capacity: 3})
	ch := make(chan Event, total)
	stop := log.Subscribe(ch)
	slow := make(chan Event, 1)
	stopSlow := log.Subscribe(slow)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			<-start
			for range perWriter {
				log.Append(Event{Kind: KindSend})
			}
		})
	}
	close(start)
	wg.Wait()
	stop()
	stopSlow()
	log.Append(Event{})
	if len(ch) != total || len(slow) != 1 || log.Stats().SubscriberDrops != total-1 {
		t.Fatalf("queued=%d slow=%d stats=%+v", len(ch), len(slow), log.Stats())
	}
	requireSequences(t, []Event{<-slow}, 1)
	for i := 1; i <= total; i++ {
		if ev := <-ch; ev.Seq != uint64(i) {
			t.Fatalf("delivery %d has seq %d", i, ev.Seq)
		}
	}
	requireSequences(t, log.Snapshot(), total-1, total, total+1)
}

func TestRedactFuncIsPreferredOverRedactor(t *testing.T) {
	red := core.NewRedactor()
	red.RegisterSecret("plain")
	log := NewLog(Options{
		Capacity: 2,
		Redactor: red,
		Redact: func(s string) string {
			return strings.ReplaceAll(s, "plain", "serialized")
		},
	})
	ev := log.Append(Event{Kind: KindSend, Payload: []byte("plain"), IsText: true, Sensitive: true})
	if string(ev.Payload) != "serialized" {
		t.Fatalf("redact func not used: %q", ev.Payload)
	}
}
