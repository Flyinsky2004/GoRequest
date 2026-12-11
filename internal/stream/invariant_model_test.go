package stream

import (
	"os"
	"testing"
)

// postFixGateEnv enables conditionalized assertions for known stream.Log
// counterexamples documented in docs/task-results/GR52-I.md. Leaving it unset
// keeps the existing test suite green while production code remains read-only
// in GR52-I.
const postFixGateEnv = "GOREQUEST_STREAM_POSTFIX_INVARIANTS"

func requirePostFixGate(t *testing.T, id string) {
	t.Helper()
	if os.Getenv(postFixGateEnv) != "1" {
		t.Skipf("conditionalized post-fix invariant %s (known counterexample in docs/task-results/GR52-I.md); set %s=1 after production fix", id, postFixGateEnv)
	}
}

// TestInvariantModel_I01_I02_I05c_RetentionSequenceAndPayloadBound checks the
// proved sequential invariants (I-01, I-02, I-05c) on the current stream.Log
// implementation for finite append prefixes well below uint64 wraparound.
func TestInvariantModel_I01_I02_I05c_RetentionSequenceAndPayloadBound(t *testing.T) {
	for _, capVal := range []int{1, 2, 3, 5} {
		const maxPayload = 4
		log := NewLog(Options{
			StreamID:        "inv-model",
			Capacity:        capVal,
			MaxPayloadBytes: maxPayload,
			Redact:          func(s string) string { return s },
		})

		checkState := func(n int) {
			t.Helper()
			st := log.Stats()
			wantRetained := min(n, capVal)
			wantOverflow := uint64(0)
			if n > capVal {
				wantOverflow = uint64(n - capVal)
			}
			if st.Capacity != capVal {
				t.Fatalf("cap=%d n=%d: Stats.Capacity=%d, want %d", capVal, n, st.Capacity, capVal)
			}
			if st.Appended != uint64(n) {
				t.Fatalf("cap=%d n=%d: Stats.Appended=%d, want %d", capVal, n, st.Appended, n)
			}
			if st.Retained != wantRetained {
				t.Fatalf("cap=%d n=%d: Stats.Retained=%d, want %d", capVal, n, st.Retained, wantRetained)
			}
			if st.Overflowed != wantOverflow {
				t.Fatalf("cap=%d n=%d: Stats.Overflowed=%d, want %d", capVal, n, st.Overflowed, wantOverflow)
			}
			if st.Appended != uint64(st.Retained)+st.Overflowed {
				t.Fatalf("cap=%d n=%d: conservation failed: appended=%d != retained=%d + overflowed=%d",
					capVal, n, st.Appended, st.Retained, st.Overflowed)
			}
			if st.Truncated > st.Appended || st.Sensitive > st.Appended || st.Overflowed > st.Appended {
				t.Fatalf("cap=%d n=%d: counter dominance violated: %+v", capVal, n, st)
			}
			lastOv := log.LastOverflow()
			if (st.Overflowed == 0) != (lastOv == 0) {
				t.Fatalf("cap=%d n=%d: LastOverflow=%d inconsistent with Overflowed=%d", capVal, n, lastOv, st.Overflowed)
			}

			log.mu.Lock()
			if log.next != st.Appended {
				gotNext := log.next
				log.mu.Unlock()
				t.Fatalf("cap=%d n=%d: next=%d != appended=%d", capVal, n, gotNext, st.Appended)
			}
			if len(log.events) != st.Retained {
				gotLen := len(log.events)
				log.mu.Unlock()
				t.Fatalf("cap=%d n=%d: len(events)=%d != Retained=%d", capVal, n, gotLen, st.Retained)
			}
			for i, ev := range log.events {
				wantSeq := st.Overflowed + uint64(i)
				if ev.Seq != wantSeq {
					log.mu.Unlock()
					t.Fatalf("cap=%d n=%d: events[%d].Seq=%d, want %d", capVal, n, i, ev.Seq, wantSeq)
				}
				if len(ev.Payload) > maxPayload {
					gotPay := len(ev.Payload)
					log.mu.Unlock()
					t.Fatalf("cap=%d n=%d: events[%d] payload len=%d > MaxPayloadBytes=%d", capVal, n, i, gotPay, maxPayload)
				}
			}
			if st.Overflowed > 0 && lastOv != log.events[len(log.events)-1].Seq {
				newest := log.events[len(log.events)-1].Seq
				log.mu.Unlock()
				t.Fatalf("cap=%d n=%d: LastOverflow=%d != newest Seq=%d", capVal, n, lastOv, newest)
			}
			log.mu.Unlock()
		}

		checkState(0)
		for step := 1; step <= capVal+4; step++ {
			payload := []byte("ab")
			if step%2 == 0 {
				payload = []byte("abcdef")
			}
			log.Append(Event{
				Kind:      KindSend,
				Direction: DirOut,
				Summary:   "m",
				Payload:   payload,
				IsText:    true,
				Sensitive: step%3 == 0,
			})
			checkState(step)
		}
	}
}

// TestConditional_I03_FirstAppendVisibleInSnapshotAndCursorZero captures the
// post-fix contract for I-03 (first appended event must be returned by
// Snapshot(), SnapshotSince(0), and SanitizedSnapshot(), and Latest() must
// distinguish empty from 1-event logs).
func TestConditional_I03_FirstAppendVisibleInSnapshotAndCursorZero(t *testing.T) {
	requirePostFixGate(t, "I-03")

	log := NewLog(Options{StreamID: "i03", Capacity: 3})
	log.Append(Event{Kind: KindInfo, Direction: DirNone, Summary: "first"})

	if got := len(log.Snapshot()); got != 1 {
		t.Fatalf("len(Snapshot()) = %d, want 1 (Stats.Retained = %d)", got, log.Stats().Retained)
	}
	if got := len(log.SnapshotSince(0)); got != 1 {
		t.Fatalf("len(SnapshotSince(0)) = %d, want 1", got)
	}
	if got := len(log.SanitizedSnapshot()); got != 1 {
		t.Fatalf("len(SanitizedSnapshot()) = %d, want 1", got)
	}
	if got := log.Latest(); got == 0 {
		t.Fatalf("Latest() = 0 after 1 append; collides with empty-log sentinel")
	}
}

// TestConditional_I05_TruncationFlagMatchesBoundAndClearsCallerFlag captures
// the post-fix contract for I-05a (clearing caller-supplied ev.Truncated when
// payload fits) and I-05b (consistent truncation accounting under redaction).
func TestConditional_I05_TruncationFlagMatchesBoundAndClearsCallerFlag(t *testing.T) {
	requirePostFixGate(t, "I-05a/I-05b")

	log := NewLog(Options{Capacity: 4, MaxPayloadBytes: 4})
	ev := log.Append(Event{
		Kind:      KindSend,
		Direction: DirOut,
		Payload:   []byte("ok"),
		IsText:    true,
		Truncated: true, // caller-supplied stale flag
	})
	if ev.Truncated && log.Stats().Truncated == 0 {
		t.Fatalf("ev.Truncated=true while Stats.Truncated=0 and PayloadLen=%d <= MaxPayloadBytes=4", ev.PayloadLen)
	}

	logExp := NewLog(Options{
		Capacity:        4,
		MaxPayloadBytes: 4,
		Redact:          func(string) string { return "[REDACTED]" },
	})
	ev2 := logExp.Append(Event{
		Kind:      KindSend,
		Direction: DirOut,
		Payload:   []byte("ab"),
		IsText:    true,
		Sensitive: true,
	})
	if ev2.Truncated && ev2.PayloadLen <= 4 {
		t.Fatalf("ev.Truncated=true despite original PayloadLen=%d <= MaxPayloadBytes=4", ev2.PayloadLen)
	}
}

// TestConditional_I06_DuplicateSubscribeStopIsIdempotentPerHandle captures the
// post-fix contract for I-06 (calling one subscription's stop() twice must not
// remove a sibling subscription registered with the same channel).
func TestConditional_I06_DuplicateSubscribeStopIsIdempotentPerHandle(t *testing.T) {
	requirePostFixGate(t, "I-06")

	log := NewLog(Options{Capacity: 4})
	ch := make(chan Event, 2)
	stop1 := log.Subscribe(ch)
	stop2 := log.Subscribe(ch)
	defer stop2()

	stop1()
	stop1() // second call must be a no-op for stop2's registration

	log.Append(Event{Kind: KindInfo, Direction: DirNone, Summary: "after-double-stop"})
	select {
	case <-ch:
	default:
		t.Fatalf("sibling subscription on shared channel was evicted by repeat stop1() call")
	}
}
