package protocolrun

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	gorilla "github.com/gorilla/websocket"

	"gorequest/internal/core"
)

type gr65FakeTransport struct {
	mu          sync.Mutex
	inbox       []Message
	closeErr    error
	closeCalls  int
	closeCodes  []int
	factsCode   int
	factsReason string
	onClose     func(code int, reason string) error
}

func (f *gr65FakeTransport) Connect(_ context.Context, _ ConnectSpec) error {
	return nil
}

func (f *gr65FakeTransport) Send(_ context.Context, payload SendPayload) (SentFact, error) {
	return SentFact{Seq: 1, Bytes: len(payload.Data)}, nil
}

func (f *gr65FakeTransport) Receive(ctx context.Context) (Message, error) {
	f.mu.Lock()
	if len(f.inbox) > 0 {
		msg := f.inbox[0]
		f.inbox = f.inbox[1:]
		f.mu.Unlock()
		return msg, nil
	}
	f.mu.Unlock()
	<-ctx.Done()
	return Message{}, ctx.Err()
}

func (f *gr65FakeTransport) Close(code int, reason string) error {
	f.mu.Lock()
	f.closeCalls++
	f.closeCodes = append(f.closeCodes, code)
	hook := f.onClose
	err := f.closeErr
	f.mu.Unlock()
	if hook != nil {
		return hook(code, reason)
	}
	return err
}

func (f *gr65FakeTransport) CloseFacts() (int, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.factsCode, f.factsReason
}

func (f *gr65FakeTransport) closeStats() (int, []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeCalls, append([]int(nil), f.closeCodes...)
}

func TestGR65CursorStartMaxMessagesDoesNotRewind(t *testing.T) {
	cases := []struct {
		name        string
		secondStep  Step
		wantState   RunState
		wantBefore  int64
		wantAfter   int64
		wantSkipped int
		wantFailed  int
		wantErrSub  string
	}{
		{
			name: "start maxMessages below main cursor preserves cursor",
			secondStep: Step{
				Action:      ActionAwait,
				Cursor:      CursorStart,
				Match:       &MatchSpec{Equals: "never"},
				Timeout:     Duration(time.Second),
				MaxMessages: 1,
			},
			wantState:   StateFailed,
			wantBefore:  2,
			wantAfter:   2,
			wantSkipped: 1,
			wantFailed:  2,
			wantErrSub:  "maxMessages",
		},
		{
			name: "start maxMessages beyond main cursor advances cursor",
			secondStep: Step{
				Action:      ActionAwait,
				Cursor:      CursorStart,
				Match:       &MatchSpec{Equals: "never"},
				Timeout:     Duration(time.Second),
				MaxMessages: 3,
			},
			wantState:   StateFailed,
			wantBefore:  2,
			wantAfter:   3,
			wantSkipped: 3,
			wantFailed:  2,
			wantErrSub:  "maxMessages",
		},
		{
			name: "start match before main cursor preserves cursor",
			secondStep: Step{
				Action:  ActionAwait,
				Cursor:  CursorStart,
				Match:   &MatchSpec{Equals: "noise"},
				Timeout: Duration(time.Second),
			},
			wantState:   StatePassed,
			wantBefore:  2,
			wantAfter:   2,
			wantSkipped: 0,
			wantFailed:  -1,
		},
		{
			name: "start timeout skip does not rewind cursor",
			secondStep: Step{
				Action:  ActionAwait,
				Cursor:  CursorStart,
				Match:   &MatchSpec{Equals: "never"},
				Timeout: Duration(20 * time.Millisecond),
			},
			wantState:   StateFailed,
			wantBefore:  2,
			wantAfter:   3,
			wantSkipped: 3,
			wantFailed:  2,
			wantErrSub:  "await timeout",
		},
		{
			name: "start timeout keep preserves cursor",
			secondStep: Step{
				Action:        ActionAwait,
				Cursor:        CursorStart,
				Match:         &MatchSpec{Equals: "never"},
				Timeout:       Duration(20 * time.Millisecond),
				KeepUnmatched: true,
			},
			wantState:   StateFailed,
			wantBefore:  2,
			wantAfter:   2,
			wantSkipped: 3,
			wantFailed:  2,
			wantErrSub:  "await timeout",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &gr65FakeTransport{inbox: []Message{
				{Seq: 1, Text: true, Data: []byte("noise")},
				{Seq: 2, Text: true, Data: []byte("target")},
				{Seq: 3, Text: true, Data: []byte("tail")},
			}}
			p := &Plan{Version: 1, Steps: []Step{
				{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "target"}, Timeout: Duration(time.Second), MaxMessages: 2},
				tc.secondStep,
				{Action: ActionClose, Code: 1000},
			}}
			res := Run(context.Background(), compiled(t, p, CompileOptions{}), tr)
			if res.State != tc.wantState || res.FailedStep != tc.wantFailed {
				t.Fatalf("state=%s failedStep=%d err=%q, want state=%s failedStep=%d", res.State, res.FailedStep, res.Error, tc.wantState, tc.wantFailed)
			}
			got := res.Steps[2]
			if got.CursorBefore != tc.wantBefore || got.CursorAfter != tc.wantAfter {
				t.Fatalf("cursor=%d->%d, want %d->%d", got.CursorBefore, got.CursorAfter, tc.wantBefore, tc.wantAfter)
			}
			if len(got.Skipped) != tc.wantSkipped {
				t.Fatalf("skipped=%d, want %d", len(got.Skipped), tc.wantSkipped)
			}
			if tc.wantErrSub != "" && !strings.Contains(got.Error, tc.wantErrSub) {
				t.Fatalf("step error=%q, want substring %q", got.Error, tc.wantErrSub)
			}
		})
	}
}

func TestGR65ReceiveBoundsDoNotOvercount(t *testing.T) {
	cases := []struct {
		name           string
		limits         Limits
		inbox          []Message
		steps          []Step
		wantState      RunState
		wantFailedStep int
		wantCount      int
		wantBytes      int64
		wantErrSub     string
		wantErrNotSub  string
	}{
		{
			name:   "maxMessageBytes rejects second message without counting it",
			limits: Limits{MaxMessageBytes: 4},
			inbox: []Message{
				{Seq: 1, Text: true, Data: []byte("ok")},
				{Seq: 2, Text: true, Data: []byte("12345")},
			},
			steps: []Step{
				{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "ok"}, Timeout: Duration(time.Second)},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "12345"}, Timeout: Duration(time.Second)},
			},
			wantState:      StateFailed,
			wantFailedStep: 2,
			wantCount:      1,
			wantBytes:      2,
			wantErrSub:     "received message exceeds 4 bytes",
		},
		{
			name:   "maxReceivedBytes rejects second message without counting it",
			limits: Limits{MaxReceivedBytes: 4},
			inbox: []Message{
				{Seq: 1, Text: true, Data: []byte("abc")},
				{Seq: 2, Text: true, Data: []byte("de")},
			},
			steps: []Step{
				{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "abc"}, Timeout: Duration(time.Second)},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "de"}, Timeout: Duration(time.Second)},
			},
			wantState:      StateFailed,
			wantFailedStep: 2,
			wantCount:      1,
			wantBytes:      3,
			wantErrSub:     "total received bytes exceed 4",
		},
		{
			name:   "maxReceivedBytes accepts exact boundary",
			limits: Limits{MaxReceivedBytes: 4},
			inbox: []Message{
				{Seq: 1, Text: true, Data: []byte("ab")},
				{Seq: 2, Text: true, Data: []byte("cd")},
			},
			steps: []Step{
				{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "ab"}, Timeout: Duration(time.Second)},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "cd"}, Timeout: Duration(time.Second)},
				{Action: ActionClose, Code: 1000},
			},
			wantState:      StatePassed,
			wantFailedStep: -1,
			wantCount:      2,
			wantBytes:      4,
		},
		{
			name:   "maxRetainMessages after consumed message reports accurate reason without counting",
			limits: Limits{MaxRetainMessages: 1, MaxReceivedBytes: 10},
			inbox: []Message{
				{Seq: 1, Text: true, Data: []byte("a")},
				{Seq: 2, Text: true, Data: []byte("b")},
			},
			steps: []Step{
				{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "a"}, Timeout: Duration(time.Second)},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "b"}, Timeout: Duration(time.Second)},
			},
			wantState:      StateFailed,
			wantFailedStep: 2,
			wantCount:      1,
			wantBytes:      1,
			wantErrSub:     "retained message bound of 1 reached; all 1 retained messages were already consumed",
			wantErrNotSub:  "did not consume messages",
		},
		{
			name:   "maxRetainMessages with unconsumed buffer keeps unconsumed reason without counting",
			limits: Limits{MaxRetainMessages: 2, MaxReceivedBytes: 10},
			inbox: []Message{
				{Seq: 1, Text: true, Data: []byte("x")},
				{Seq: 2, Text: true, Data: []byte("yy")},
				{Seq: 3, Text: true, Data: []byte("zzz")},
			},
			steps: []Step{
				{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
				{Action: ActionAwait, Match: &MatchSpec{Equals: "never"}, Timeout: Duration(time.Second)},
			},
			wantState:      StateFailed,
			wantFailedStep: 1,
			wantCount:      2,
			wantBytes:      3,
			wantErrSub:     "retained message bound of 2 reached; the plan did not consume messages",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &gr65FakeTransport{inbox: tc.inbox}
			p := &Plan{Version: 1, Limits: tc.limits, Steps: tc.steps}
			res := Run(context.Background(), compiled(t, p, CompileOptions{}), tr)
			if res.State != tc.wantState || res.FailedStep != tc.wantFailedStep {
				t.Fatalf("state=%s failedStep=%d err=%q, want state=%s failedStep=%d", res.State, res.FailedStep, res.Error, tc.wantState, tc.wantFailedStep)
			}
			if res.ReceivedCount != tc.wantCount || res.BytesReceived != tc.wantBytes {
				t.Fatalf("received=%d bytes=%d, want %d/%d", res.ReceivedCount, res.BytesReceived, tc.wantCount, tc.wantBytes)
			}
			if tc.wantErrSub != "" && !strings.Contains(res.Error, tc.wantErrSub) {
				t.Fatalf("error=%q, want substring %q", res.Error, tc.wantErrSub)
			}
			if tc.wantErrNotSub != "" && strings.Contains(res.Error, tc.wantErrNotSub) {
				t.Fatalf("error=%q must not contain %q", res.Error, tc.wantErrNotSub)
			}
		})
	}
}

func TestGR65CloseAndLateCancelSemantics(t *testing.T) {
	t.Run("explicit close failure closes once and preserves explicit code", func(t *testing.T) {
		tr := &gr65FakeTransport{
			closeErr:    errors.New("close boom"),
			factsCode:   1008,
			factsReason: "peer",
		}
		p := &Plan{Version: 1, Steps: []Step{
			{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
			{Action: ActionClose, Code: 1000, Reason: "done"},
		}}
		res := Run(context.Background(), compiled(t, p, CompileOptions{}), tr)
		calls, codes := tr.closeStats()
		if calls != 1 || len(codes) != 1 || codes[0] != 1000 {
			t.Fatalf("close calls=%d codes=%v, want 1 call with [1000]", calls, codes)
		}
		if res.State != StateFailed || res.FailedStep != 1 {
			t.Fatalf("state=%s failedStep=%d err=%q", res.State, res.FailedStep, res.Error)
		}
		if res.CloseCode != 1000 || res.CloseReason != "done" {
			t.Fatalf("close facts=%d %q, want 1000 \"done\"", res.CloseCode, res.CloseReason)
		}
		if !strings.Contains(res.Error, "close failed: close boom") {
			t.Fatalf("error=%q", res.Error)
		}
	})

	t.Run("explicit close reason is redacted", func(t *testing.T) {
		secret := "s3cret-close-9"
		tr := &gr65FakeTransport{}
		p := &Plan{Version: 1, Steps: []Step{
			{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
			{Action: ActionClose, Code: 1000, Reason: "bye " + secret},
		}}
		cp := compiled(t, p, CompileOptions{})
		cp.Redactor.RegisterSecret(secret)
		res := Run(context.Background(), cp, tr)
		if res.State != StatePassed {
			t.Fatalf("state=%s err=%q", res.State, res.Error)
		}
		if strings.Contains(res.CloseReason, secret) || !strings.Contains(res.CloseReason, "***") {
			t.Fatalf("result close reason leaked secret: %q", res.CloseReason)
		}
		if strings.Contains(res.Steps[1].CloseReason, secret) || !strings.Contains(res.Steps[1].CloseReason, "***") {
			t.Fatalf("step close reason leaked secret: %q", res.Steps[1].CloseReason)
		}
	})

	t.Run("automatic close failure appends located failed step without fake close code", func(t *testing.T) {
		tr := &gr65FakeTransport{closeErr: errors.New("auto boom")}
		p := &Plan{Version: 1, Steps: []Step{
			{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
		}}
		res := Run(context.Background(), compiled(t, p, CompileOptions{}), tr)
		calls, codes := tr.closeStats()
		if calls != 1 || len(codes) != 1 || codes[0] != 1000 {
			t.Fatalf("close calls=%d codes=%v, want 1 call with [1000]", calls, codes)
		}
		if res.State != StateFailed || res.FailedStep != 1 || len(res.Steps) != 2 {
			t.Fatalf("state=%s failedStep=%d steps=%d err=%q", res.State, res.FailedStep, len(res.Steps), res.Error)
		}
		sr := res.Steps[res.FailedStep]
		if sr.Action != ActionClose || sr.Label != "automatic close" || sr.State != StateFailed {
			t.Fatalf("auto close step=%+v", sr)
		}
		if res.CloseCode != 0 || sr.CloseCode != 0 {
			t.Fatalf("wire close code must stay 0 when no close frame was observed: res=%d sr=%d", res.CloseCode, sr.CloseCode)
		}
		if !strings.Contains(res.Error, "automatic close (code 1000) failed: auto boom") {
			t.Fatalf("error=%q", res.Error)
		}
	})

	t.Run("automatic close failure preserves peer close facts", func(t *testing.T) {
		secret := "peer-secret-42"
		tr := &gr65FakeTransport{
			closeErr:    errors.New("already closed"),
			factsCode:   4001,
			factsReason: "bye " + secret,
		}
		p := &Plan{Version: 1, Steps: []Step{
			{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"},
		}}
		cp := compiled(t, p, CompileOptions{})
		cp.Redactor.RegisterSecret(secret)
		res := Run(context.Background(), cp, tr)
		if res.State != StateFailed || res.FailedStep != 1 {
			t.Fatalf("state=%s failedStep=%d err=%q", res.State, res.FailedStep, res.Error)
		}
		if res.CloseCode != 4001 || strings.Contains(res.CloseReason, secret) || !strings.Contains(res.CloseReason, "***") {
			t.Fatalf("unexpected close facts: code=%d reason=%q", res.CloseCode, res.CloseReason)
		}
	})

	t.Run("late cancel or deadline does not overwrite committed pass", func(t *testing.T) {
		cases := []struct {
			name     string
			deadline bool
			explicit bool
		}{
			{name: "explicit close with late cancel", explicit: true},
			{name: "auto close with late cancel", explicit: false},
			{name: "auto close with late deadline", deadline: true, explicit: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var ctx context.Context
				var cancel context.CancelFunc
				if tc.deadline {
					ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(20*time.Millisecond))
				} else {
					ctx, cancel = context.WithCancel(context.Background())
				}
				defer cancel()

				tr := &gr65FakeTransport{
					onClose: func(int, string) error {
						if !tc.deadline {
							cancel()
						}
						<-ctx.Done()
						return nil
					},
				}
				steps := []Step{{Action: ActionConnect, URL: "ws://127.0.0.1:1/ws"}}
				if tc.explicit {
					steps = append(steps, Step{Action: ActionClose, Code: 1000, Reason: "done"})
				}
				p := &Plan{Version: 1, Steps: steps}
				res := Run(ctx, compiled(t, p, CompileOptions{}), tr)
				if res.State != StatePassed || res.FailedStep != -1 || res.Error != "" || res.CloseCode != 1000 {
					t.Fatalf("committed pass was overwritten: %+v", res)
				}
			})
		}
	})

	t.Run("unknown action fails instead of passing silently", func(t *testing.T) {
		tr := &gr65FakeTransport{}
		cp := &CompiledPlan{
			Name: "unknown-action",
			Steps: []CompiledStep{
				{Action: ActionConnect, Connect: &ConnectSpec{URL: "ws://127.0.0.1:1/ws"}},
				{Action: Action("teleport")},
			},
		}
		res := Run(context.Background(), cp, tr)
		if res.State != StateFailed || res.FailedStep != 1 || !strings.Contains(res.Error, "unknown action") {
			t.Fatalf("unknown action result=%+v", res)
		}
	})

	t.Run("close step without spec still aborts transport", func(t *testing.T) {
		tr := &gr65FakeTransport{}
		cp := &CompiledPlan{
			Name: "nil-close-spec",
			Steps: []CompiledStep{
				{Action: ActionConnect, Connect: &ConnectSpec{URL: "ws://127.0.0.1:1/ws"}},
				{Action: ActionClose},
			},
		}
		res := Run(context.Background(), cp, tr)
		calls, codes := tr.closeStats()
		if res.State != StateFailed || res.FailedStep != 1 {
			t.Fatalf("result=%+v", res)
		}
		if calls != 1 || len(codes) != 1 || codes[0] != 1011 {
			t.Fatalf("abort close calls=%d codes=%v, want 1 call with [1011]", calls, codes)
		}
	})
}

func TestGR65TransportQueueOverflow(t *testing.T) {
	newTransport := func(cap int) (*WebSocketTransport, chan Message, chan struct{}, chan struct{}) {
		frames := make(chan Message, cap)
		overflowCh := make(chan struct{})
		done := make(chan struct{})
		tr := &WebSocketTransport{
			frames:     frames,
			overflowCh: overflowCh,
			done:       done,
		}
		return tr, frames, overflowCh, done
	}

	t.Run("overflow fails immediately without timeout mask or new frames", func(t *testing.T) {
		tr, frames, overflowCh, _ := newTransport(1)
		if !tr.enqueueFrame(frames, overflowCh, Message{Seq: 1, Text: true, Data: []byte("f1")}) {
			t.Fatal("first frame must enqueue")
		}
		if tr.enqueueFrame(frames, overflowCh, Message{Seq: 2, Text: true, Data: []byte("f2")}) {
			t.Fatal("second frame must trigger overflow")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := tr.Receive(ctx)
		if !core.IsRun(err) || !errors.Is(err, errFrameQueueOverflow) {
			t.Fatalf("got err=%v, want RunError wrapping errFrameQueueOverflow", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("overflow masked as deadline exceeded: %v", err)
		}
	})

	t.Run("overflow blocks subsequent gap frames even after slot would open", func(t *testing.T) {
		tr, frames, overflowCh, _ := newTransport(1)
		if !tr.enqueueFrame(frames, overflowCh, Message{Seq: 1, Text: true, Data: []byte("f1")}) {
			t.Fatal("first frame must enqueue")
		}
		if tr.enqueueFrame(frames, overflowCh, Message{Seq: 2, Text: true, Data: []byte("f2")}) {
			t.Fatal("second frame must trigger overflow")
		}
		if tr.enqueueFrame(frames, overflowCh, Message{Seq: 3, Text: true, Data: []byte("f3")}) {
			t.Fatal("post-overflow frame must be rejected")
		}
		for i := 0; i < 2; i++ {
			_, err := tr.Receive(context.Background())
			if !core.IsRun(err) || !errors.Is(err, errFrameQueueOverflow) {
				t.Fatalf("call %d got err=%v, want overflow", i, err)
			}
		}
	})

	t.Run("overflow wakes blocked Receive without any new frame", func(t *testing.T) {
		tr, _, _, _ := newTransport(1)
		errCh := make(chan error, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		go func() {
			_, err := tr.Receive(ctx)
			errCh <- err
		}()
		// Yield briefly so Receive is waiting in select; setOverflow closes
		// overflowCh directly without touching frames (avoiding unbuffered
		// channel rendezvous).
		time.Sleep(15 * time.Millisecond)
		tr.setOverflow(errFrameQueueOverflow.Error())
		select {
		case err := <-errCh:
			if !core.IsRun(err) || !errors.Is(err, errFrameQueueOverflow) {
				t.Fatalf("blocked Receive got err=%v, want overflow", err)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatal("blocked Receive was not woken by overflow")
		}
	})

	t.Run("overflow beats closed done and canceled ctx", func(t *testing.T) {
		tr, frames, overflowCh, done := newTransport(1)
		if !tr.enqueueFrame(frames, overflowCh, Message{Seq: 1, Text: true, Data: []byte("f1")}) {
			t.Fatal("first frame must enqueue")
		}
		if tr.enqueueFrame(frames, overflowCh, Message{Seq: 2, Text: true, Data: []byte("f2")}) {
			t.Fatal("second frame must overflow")
		}
		close(done)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := tr.Receive(ctx); !core.IsRun(err) || !errors.Is(err, errFrameQueueOverflow) {
			t.Fatalf("Receive got err=%v, want overflow", err)
		}
		if _, err := tr.Send(context.Background(), SendPayload{Text: true, Data: []byte("hi")}); !core.IsRun(err) || !errors.Is(err, errFrameQueueOverflow) {
			t.Fatalf("Send got err=%v, want overflow", err)
		}
	})
}

func TestGR65LiveWebSocketQueueOverflowWithoutNewFrames(t *testing.T) {
	stopServer := make(chan struct{})
	upgrader := gorilla.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for i := 0; i < defaultFrameQueue+2; i++ {
			if err := c.WriteMessage(gorilla.TextMessage, []byte(fmt.Sprintf("m-%d", i))); err != nil {
				return
			}
		}
		<-stopServer
	}))
	t.Cleanup(func() {
		close(stopServer)
		srv.Close()
	})
	url := "ws" + strings.TrimPrefix(srv.URL, "http")

	tr := NewWebSocketTransport(liveBaseOptions(t), Limits{TotalTimeout: Duration(5 * time.Second)})
	if err := tr.Connect(context.Background(), ConnectSpec{URL: url}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() {
		_ = tr.Close(1011, "overflow")
	}()

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for !tr.overflowed() {
		select {
		case <-timer.C:
			t.Fatal("transport did not latch frame queue overflow")
		case <-ticker.C:
		}
	}

	recvCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	for i := 0; i < 2; i++ {
		_, err := tr.Receive(recvCtx)
		if !core.IsRun(err) || !errors.Is(err, errFrameQueueOverflow) {
			t.Fatalf("call %d got err=%v, want RunError wrapping errFrameQueueOverflow", i, err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("call %d masked overflow as deadline exceeded: %v", i, err)
		}
	}
}
