package capture

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type helperTestKey struct{}

func withPlatformManageHelper(t *testing.T, fn func(context.Context, HelperAction) (HelperState, error)) {
	t.Helper()
	previous := platformManageHelper
	platformManageHelper = fn
	t.Cleanup(func() { platformManageHelper = previous })
}

func TestHelperContractValues(t *testing.T) {
	states := map[HelperState]string{
		HelperUnsupported:   "unsupported",
		HelperLegacy:        "legacy",
		HelperUntrusted:     "untrusted",
		HelperMisplaced:     "misplaced",
		HelperMissing:       "missing",
		HelperLocalInstall:  "local_install",
		HelperLocalPending:  "local_pending",
		HelperLocalInactive: "local_inactive",
		HelperNotRegistered: "not_registered",
		HelperNeedsApproval: "needs_approval",
		HelperEnabled:       "enabled",
		HelperUnavailable:   "unavailable",
	}
	for state, want := range states {
		if string(state) != want {
			t.Errorf("state %q: got %q", want, state)
		}
	}
	actions := map[HelperAction]string{
		HelperInspect:      "inspect",
		HelperInstall:      "install",
		HelperOpenSettings: "open_settings",
	}
	for action, want := range actions {
		if string(action) != want {
			t.Errorf("action %q: got %q", want, action)
		}
	}
}

func TestManageHelperRejectsUnknownAction(t *testing.T) {
	called := false
	withPlatformManageHelper(t, func(context.Context, HelperAction) (HelperState, error) {
		called = true
		return HelperEnabled, nil
	})
	state, err := ManageHelper(context.Background(), HelperAction("uninstall"))
	if !errors.Is(err, ErrDeviceUnavailable) || state != HelperUnsupported || called {
		t.Fatalf("unknown action: state=%q err=%v called=%v", state, err, called)
	}
}

func TestManageHelperHonorsCanceledContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	deadline, cancelDeadline := context.WithTimeout(context.Background(), -time.Second)
	defer cancelDeadline()
	tests := []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"canceled", canceled, context.Canceled},
		{"deadline", deadline, context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			withPlatformManageHelper(t, func(context.Context, HelperAction) (HelperState, error) {
				called = true
				return HelperEnabled, nil
			})
			state, err := ManageHelper(tt.ctx, HelperInspect)
			if !errors.Is(err, tt.want) || state != HelperUnavailable || called {
				t.Fatalf("canceled context: state=%q err=%v called=%v", state, err, called)
			}
		})
	}
}

func TestManageHelperWithoutPlatformOwner(t *testing.T) {
	withPlatformManageHelper(t, nil)
	if state, err := ManageHelper(context.Background(), HelperInspect); state != HelperUnsupported || err != nil {
		t.Fatalf("inspect without owner: state=%q err=%v", state, err)
	}
	for _, action := range []HelperAction{HelperInstall, HelperOpenSettings} {
		if state, err := ManageHelper(context.Background(), action); state != HelperUnsupported || !errors.Is(err, ErrDeviceUnavailable) {
			t.Fatalf("%s without owner: state=%q err=%v", action, state, err)
		}
	}
}

func TestManageHelperDelegatesToPlatform(t *testing.T) {
	var gotAction HelperAction
	var gotContext context.Context
	withPlatformManageHelper(t, func(ctx context.Context, action HelperAction) (HelperState, error) {
		gotAction, gotContext = action, ctx
		return HelperNeedsApproval, nil
	})
	ctx := context.WithValue(context.Background(), helperTestKey{}, "request")
	state, err := ManageHelper(ctx, HelperInstall)
	if err != nil || state != HelperNeedsApproval || gotAction != HelperInstall || gotContext != ctx {
		t.Fatalf("delegate: state=%q err=%v action=%q context=%v", state, err, gotAction, gotContext)
	}
}

func TestManageHelperSanitizesPlatformResult(t *testing.T) {
	tests := []struct {
		name      string
		state     HelperState
		err       error
		wantState HelperState
		wantErr   error
	}{
		{"fixed error", HelperUntrusted, ErrComponent, HelperUntrusted, ErrComponent},
		{"wrapped fixed error", HelperMissing, fmt.Errorf("bundle: %w", ErrPermission), HelperMissing, ErrPermission},
		{"foreign error", HelperUnavailable, errors.New("raw system detail"), HelperUnavailable, ErrService},
		{"unknown state", HelperState("raw system detail"), nil, HelperUnavailable, nil},
		{"wrapped context error", HelperNeedsApproval, fmt.Errorf("approve: %w", context.Canceled), HelperNeedsApproval, context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withPlatformManageHelper(t, func(context.Context, HelperAction) (HelperState, error) {
				return tt.state, tt.err
			})
			state, err := ManageHelper(context.Background(), HelperInspect)
			if state != tt.wantState || !errors.Is(err, tt.wantErr) {
				t.Fatalf("sanitize: state=%q err=%v, want state=%q err=%v", state, err, tt.wantState, tt.wantErr)
			}
			if tt.name == "foreign error" && err != ErrService {
				t.Fatalf("foreign error leaked: %v", err)
			}
		})
	}
}
