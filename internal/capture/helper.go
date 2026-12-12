package capture

import (
	"context"
	"errors"
)

// HelperState reports the installation state of the privileged TUN helper.
// These fixed values cross the UI boundary and never carry paths, account
// names, or raw system text.
type HelperState string

const (
	// HelperUnsupported means the platform has no helper install step, such as
	// Windows; TUN keeps its original component and UAC flow.
	HelperUnsupported HelperState = "unsupported"
	// HelperLegacy means macOS 12 may only use the administrator-provisioned
	// helper; there is no in-app install flow.
	HelperLegacy HelperState = "legacy"
	// HelperUntrusted means the signature or team does not meet the trust
	// requirements; installation must not be offered.
	HelperUntrusted HelperState = "untrusted"
	// HelperMisplaced means the full app is not under /Applications.
	HelperMisplaced HelperState = "misplaced"
	// HelperMissing means the app bundle lacks a required helper component.
	HelperMissing HelperState = "missing"
	// Local builds use Apple Installer instead of team-based registration.
	HelperLocalInstall  HelperState = "local_install"
	HelperLocalPending  HelperState = "local_pending"
	HelperLocalInactive HelperState = "local_inactive"
	// HelperNotRegistered means the helper can be installed by explicit user
	// action.
	HelperNotRegistered HelperState = "not_registered"
	// HelperNeedsApproval means registration happened but the user has not
	// approved the login item and extension in System Settings yet.
	HelperNeedsApproval HelperState = "needs_approval"
	// HelperEnabled means the system approved the helper. It does not mean the
	// TUN device has started.
	HelperEnabled HelperState = "enabled"
	// HelperUnavailable means detection or management failed.
	HelperUnavailable HelperState = "unavailable"
)

// HelperAction is an explicit user request. Visiting the capture page is not
// an action; installing and opening System Settings are.
type HelperAction string

const (
	HelperInspect      HelperAction = "inspect"
	HelperInstall      HelperAction = "install"
	HelperOpenSettings HelperAction = "open_settings"
)

// platformManageHelper is registered by the Darwin implementation in its init
// function. It stays nil elsewhere so this package builds for every target.
var platformManageHelper func(context.Context, HelperAction) (HelperState, error)

// ManageHelper validates the action and delegates to the platform owner. It
// does not start work for an already-cancelled caller, and only fixed states
// and capture or context errors cross this boundary.
func ManageHelper(ctx context.Context, action HelperAction) (HelperState, error) {
	switch action {
	case HelperInspect, HelperInstall, HelperOpenSettings:
	default:
		return HelperUnsupported, ErrDeviceUnavailable
	}
	if err := ctx.Err(); err != nil {
		return HelperUnavailable, err
	}
	if platformManageHelper == nil {
		if action == HelperInspect {
			return HelperUnsupported, nil
		}
		return HelperUnsupported, ErrDeviceUnavailable
	}
	state, err := platformManageHelper(ctx, action)
	return sanitizeHelperState(state), sanitizeHelperError(err)
}

func sanitizeHelperState(state HelperState) HelperState {
	switch state {
	case HelperLocalInstall, HelperLocalPending, HelperLocalInactive, HelperUnsupported, HelperLegacy, HelperUntrusted, HelperMisplaced,
		HelperMissing, HelperNotRegistered, HelperNeedsApproval, HelperEnabled,
		HelperUnavailable:
		return state
	default:
		return HelperUnavailable
	}
}

// The platform implementation reports one of capture's fixed errors; anything
// else becomes a fixed failure rather than raw system or process text.
func sanitizeHelperError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	for _, fixed := range []error{ErrPermission, ErrConflict, ErrComponent, ErrDeviceUnavailable, ErrService} {
		if errors.Is(err, fixed) {
			return fixed
		}
	}
	return ErrService
}
