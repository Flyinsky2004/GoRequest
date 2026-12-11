package stream

import "testing"

// TestInvariantModel_I01_I02_RetentionAndSequenceContiguity checks the proved
// sequential invariants (I-01, I-02) on stream.Log for finite append prefixes
// well below uint64 wraparound.
//
// The current implementation initializes next=0 (0-based Seq); this test
// captures baseSeq := log.next right after NewLog so all sequence assertions
// remain valid under both the current 0-based start and a future 1-based I-03
// fix, without locking in an undecided fix choice. Candidate counterexamples
// (I-03, I-05a/b, I-06) remain documented in docs/task-results/GR52-I.md and
// checked by scripts/check-stream-invariants.py.
func TestInvariantModel_I01_I02_RetentionAndSequenceContiguity(t *testing.T) {
	for _, capVal := range []int{1, 2, 3, 5} {
		const maxPayload = 4
		log := NewLog(Options{
			StreamID:        "inv-model",
			Capacity:        capVal,
			MaxPayloadBytes: maxPayload,
			Redact:          func(s string) string { return s },
		})

		log.mu.Lock()
		baseSeq := log.next
		log.mu.Unlock()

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
			gotNext := log.next
			retained := append([]Event(nil), log.events...)
			log.mu.Unlock()

			if gotNext != baseSeq+st.Appended {
				t.Fatalf("cap=%d n=%d: next=%d != baseSeq(%d)+appended(%d)", capVal, n, gotNext, baseSeq, st.Appended)
			}
			if len(retained) != st.Retained {
				t.Fatalf("cap=%d n=%d: len(events)=%d != Retained=%d", capVal, n, len(retained), st.Retained)
			}
			for i, ev := range retained {
				wantSeq := baseSeq + st.Overflowed + uint64(i)
				if ev.Seq != wantSeq {
					t.Fatalf("cap=%d n=%d: events[%d].Seq=%d, want %d", capVal, n, i, ev.Seq, wantSeq)
				}
				if i > 0 && ev.Seq != retained[i-1].Seq+1 {
					t.Fatalf("cap=%d n=%d: non-contiguous seq at %d: %d -> %d", capVal, n, i, retained[i-1].Seq, ev.Seq)
				}
				// SnapshotSince(ev.Seq) returns the exact strictly-greater retained suffix.
				suffix := log.SnapshotSince(Cursor(ev.Seq))
				wantSuffix := retained[i+1:]
				if len(suffix) != len(wantSuffix) {
					t.Fatalf("cap=%d n=%d: SnapshotSince(%d) len=%d, want %d", capVal, n, ev.Seq, len(suffix), len(wantSuffix))
				}
				for j := range suffix {
					if suffix[j].Seq != wantSuffix[j].Seq {
						t.Fatalf("cap=%d n=%d: SnapshotSince(%d)[%d].Seq=%d, want %d", capVal, n, ev.Seq, j, suffix[j].Seq, wantSuffix[j].Seq)
					}
				}
			}
			if st.Overflowed > 0 && lastOv != retained[len(retained)-1].Seq {
				t.Fatalf("cap=%d n=%d: LastOverflow=%d != newest Seq=%d", capVal, n, lastOv, retained[len(retained)-1].Seq)
			}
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

// TestInvariantModel_I05c_I05d_StoredPayloadBoundAndPostRedactionContract checks
// the proved ring payload byte bound (I-05c) and the current implementation's
// post-redaction truncation contract (I-05d, when caller passes Truncated=false).
func TestInvariantModel_I05c_I05d_StoredPayloadBoundAndPostRedactionContract(t *testing.T) {
	redactors := []struct {
		name string
		fn   func(string) string
		// expectedPostLen returns the post-redaction length for an input event.
		expectedPostLen func(origLen int, isText, sensitive bool) int
	}{
		{
			name: "identity",
			fn:   func(s string) string { return s },
			expectedPostLen: func(origLen int, isText, sensitive bool) int {
				if !sensitive || origLen == 0 {
					return origLen
				}
				if !isText {
					return len(redactedPayloadMask)
				}
				return origLen
			},
		},
		{
			name: "expand10",
			fn:   func(string) string { return "0123456789" },
			expectedPostLen: func(origLen int, isText, sensitive bool) int {
				if !sensitive || origLen == 0 {
					return origLen
				}
				if !isText {
					return len(redactedPayloadMask)
				}
				return 10
			},
		},
		{
			name: "shrink1",
			fn:   func(string) string { return "x" },
			expectedPostLen: func(origLen int, isText, sensitive bool) int {
				if !sensitive || origLen == 0 {
					return origLen
				}
				if !isText {
					return len(redactedPayloadMask)
				}
				return 1
			},
		},
	}

	inputs := []struct {
		payload   []byte
		isText    bool
		sensitive bool
	}{
		{payload: nil, isText: true, sensitive: true},
		{payload: []byte("ab"), isText: true, sensitive: false},
		{payload: []byte("ab"), isText: true, sensitive: true},
		{payload: []byte("abcdefgh"), isText: true, sensitive: true},
		{payload: []byte{0x01}, isText: false, sensitive: true},
		{payload: []byte{0x01, 0x02, 0x03, 0x04, 0x05}, isText: false, sensitive: false},
	}

	for _, maxPayload := range []int{1, 2, 4} {
		for _, r := range redactors {
			log := NewLog(Options{
				StreamID:        "inv-bound",
				Capacity:        len(inputs),
				MaxPayloadBytes: maxPayload,
				Redact:          r.fn,
			})
			var wantTruncCount uint64
			for _, in := range inputs {
				ev := log.Append(Event{
					Kind:      KindSend,
					Direction: DirOut,
					Payload:   in.payload,
					IsText:    in.isText,
					Sensitive: in.sensitive,
				})
				if ev.PayloadLen != len(in.payload) {
					t.Fatalf("max=%d redact=%s: PayloadLen=%d, want %d", maxPayload, r.name, ev.PayloadLen, len(in.payload))
				}
				if len(ev.Payload) > maxPayload {
					t.Fatalf("max=%d redact=%s: stored payload len=%d > MaxPayloadBytes=%d", maxPayload, r.name, len(ev.Payload), maxPayload)
				}
				postLen := r.expectedPostLen(len(in.payload), in.isText, in.sensitive)
				wantTrunc := postLen > maxPayload
				if ev.Truncated != wantTrunc {
					t.Fatalf("max=%d redact=%s orig=%d post=%d: ev.Truncated=%v, want %v",
						maxPayload, r.name, len(in.payload), postLen, ev.Truncated, wantTrunc)
				}
				if wantTrunc {
					wantTruncCount++
				}
			}
			if got := log.Stats().Truncated; got != wantTruncCount {
				t.Fatalf("max=%d redact=%s: Stats.Truncated=%d, want %d", maxPayload, r.name, got, wantTruncCount)
			}
		}
	}
}
