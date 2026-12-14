package localstate

import (
	"encoding/json"
	"testing"
	"time"
)

// GR62H: the optional "timed" marker is preserved by both BuildRecord policies
// and by JSON round-trips, while legacy records without it still load. A
// measured zero (including a sub-millisecond value truncated to 0ms) is not the
// same as missing timing; the display layer distinguishes them.

func TestGR62HBuildRecordKeepsTimedMarkerInBothPolicies(t *testing.T) {
	in := HistoryInput{
		Method:        "GET",
		URL:           "https://api.test/slow?token=s3cr3t",
		Outcome:       OutcomeCanceled,
		Duration:      3840 * time.Millisecond,
		DurationTimed: true,
		Error:         "request canceled",
	}
	for name, p := range map[string]Policy{"redacted": DefaultPolicy(), "full": FullPolicy()} {
		rec := BuildRecord(in, p)
		if rec.DurationMs != 3840 || !rec.DurationTimed {
			t.Fatalf("%s policy: duration = %d, timed = %v; want 3840, true", name, rec.DurationMs, rec.DurationTimed)
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		var back Record
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("%s policy: round-trip: %v", name, err)
		}
		if back.DurationMs != 3840 || !back.DurationTimed {
			t.Fatalf("%s policy: round-trip lost the timing: %+v (json %s)", name, back, raw)
		}
	}
}

func TestGR62HZeroAndSubMillisecondDurationsStayTimed(t *testing.T) {
	cases := []struct {
		name string
		in   time.Duration
		want int64
	}{
		{"measured zero", 0, 0},
		{"sub-millisecond truncates to zero", 400 * time.Microsecond, 0},
		{"millisecond truncation", 1500 * time.Microsecond, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := BuildRecord(HistoryInput{
				Method: "GET", URL: "http://x", Outcome: OutcomeCanceled,
				Duration: tc.in, DurationTimed: true,
			}, DefaultPolicy())
			if rec.DurationMs != tc.want || !rec.DurationTimed {
				t.Fatalf("duration = %d, timed = %v; want %d, true", rec.DurationMs, rec.DurationTimed, tc.want)
			}
		})
	}
}

func TestGR62HLegacyRecordAndNegativeDurationHaveNoMarker(t *testing.T) {
	var legacy Record
	line := []byte(`{"schemaVersion":1,"ts":"2026-12-15T09:30:00Z","method":"GET","url":"http://x","durationMs":0}`)
	if err := json.Unmarshal(line, &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.DurationTimed || legacy.DurationMs != 0 {
		t.Fatalf("legacy record must read as unmeasured: %+v", legacy)
	}

	rec := BuildRecord(HistoryInput{
		Method: "GET", URL: "http://x", Outcome: OutcomeError,
		Duration: -time.Second, DurationTimed: true,
	}, DefaultPolicy())
	if rec.DurationTimed || rec.DurationMs != 0 {
		t.Fatalf("negative duration must be stored as unmeasured: %+v", rec)
	}
}
