//go:build darwin

package capture

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
	"golang.org/x/sys/unix"

	"gorequest/internal/maclocal"
)

func init() { platformManageHelper = gr55SMManage }

var gr55SMGate = make(chan struct{}, 1)

// The native calls are synchronous and can't be interrupted. Bound the caller's
// wait, but keep the slot until the native worker has actually finished.
func gr55SMManage(parent context.Context, action HelperAction) (HelperState, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		return HelperUnavailable, ctx.Err()
	case gr55SMGate <- struct{}{}:
	}
	type result struct {
		state HelperState
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-gr55SMGate }()
		state, err := gr55SMRequest(ctx, action)
		done <- result{state, err}
	}()
	select {
	case <-ctx.Done():
		return HelperUnavailable, ctx.Err()
	case r := <-done:
		if err := ctx.Err(); err != nil {
			return HelperUnavailable, err
		}
		return r.state, r.err
	}
}

func gr55SMRequest(ctx context.Context, action HelperAction) (HelperState, error) {
	if err := ctx.Err(); err != nil {
		return HelperUnavailable, err
	}
	version, err := unix.Sysctl("kern.osproductversion")
	major, _, _ := strings.Cut(version, ".")
	n, parseErr := strconv.Atoi(major)
	if err != nil || parseErr != nil || n < 12 {
		return HelperUnavailable, ErrService
	}
	if n == 12 {
		return gr55SMBlocked(action, HelperLegacy)
	}
	if os.Getuid() == 0 || os.Geteuid() != os.Getuid() {
		return HelperUnavailable, ErrPermission
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	api := gr55SMLoad()
	if api == nil {
		return HelperUnavailable, ErrService
	}
	pool := gr55SMClass("NSAutoreleasePool").Send(objc.RegisterName("new"))
	if pool == 0 {
		return HelperUnavailable, ErrService
	}
	defer pool.Send(objc.RegisterName("drain"))

	app := gr55SMClass("NSBundle").Send(objc.RegisterName("mainBundle"))
	root := gr55SMText(app.Send(objc.RegisterName("bundlePath")))
	exe, err := os.Executable()
	if err != nil || app == 0 {
		return HelperUnavailable, ErrService
	}
	if !gr55SMLocation(root, exe) {
		return gr55SMBlocked(action, HelperMisplaced)
	}
	if !gr55SMEqual(app.Send(objc.RegisterName("executablePath")), exe) ||
		!gr55SMEqual(app.Send(objc.RegisterName("bundleIdentifier")), gr55SMDesktop) {
		return gr55SMBlocked(action, HelperUntrusted)
	}
	files, blocked := gr55SMSnapshot(root, exe)
	if blocked != "" {
		return gr55SMBlocked(action, blocked)
	}
	// Never treat a broken team signature as a local build. Require valid
	// ad-hoc signatures for both components and the running desktop.
	if pair, ok := maclocal.Identify(ctx, root, macHelperPath(exe)); ok {
		if current, failure := gr55SMSnapshot(root, exe); failure != "" || current != files {
			return gr55SMBlocked(action, HelperUntrusted)
		}
		return localHelper(ctx, action, macHelperPath(exe), pair)
	}
	if !api.verify(root, files.plist) {
		return gr55SMBlocked(action, HelperUntrusted)
	}
	if err := ctx.Err(); err != nil {
		return HelperUnavailable, err
	}
	service := gr55SMDaemon()
	if service == 0 {
		return HelperUnavailable, ErrService
	}
	state, statusErr := gr55SMStatus(int64(service.Send(objc.RegisterName("status"))))
	// ServiceManagement resolves the plist by name in the main bundle. Reject
	// any changed component between verification and using that name.
	if current, failure := gr55SMSnapshot(root, exe); failure != "" || current != files {
		return gr55SMBlocked(action, HelperUntrusted)
	}
	if err := ctx.Err(); err != nil {
		return HelperUnavailable, err
	}
	if statusErr != nil {
		return state, statusErr
	}
	proceed, err := gr55SMShouldAct(action, state)
	if !proceed {
		return state, err
	}
	if action == HelperOpenSettings {
		return state, gr55SMSettings(ctx)
	}
	registered, err := api.register(ctx, service)
	if current, failure := gr55SMSnapshot(root, exe); failure != "" || current != files {
		return HelperUntrusted, ErrComponent
	}
	return registered, err
}

func gr55SMShouldAct(action HelperAction, state HelperState) (bool, error) {
	switch action {
	case HelperInspect:
		return false, nil
	case HelperInstall:
		switch state {
		case HelperNotRegistered:
			return true, nil
		case HelperNeedsApproval, HelperEnabled:
			return false, nil // repeated request, already registered
		default:
			return false, ErrComponent
		}
	case HelperOpenSettings:
		if state == HelperNeedsApproval {
			return true, nil
		}
		return false, ErrPermission
	default:
		return false, ErrDeviceUnavailable
	}
}

func gr55SMBlocked(action HelperAction, state HelperState) (HelperState, error) {
	if action == HelperInspect {
		return state, nil
	}
	if state == HelperLegacy {
		return state, ErrDeviceUnavailable
	}
	return state, ErrComponent
}

// SMAppServiceStatus is an NSInteger. Never infer approval from register's BOOL.
func gr55SMStatus(status int64) (HelperState, error) {
	switch status {
	case 0:
		return HelperNotRegistered, nil
	case 1:
		return HelperEnabled, nil
	case 2:
		return HelperNeedsApproval, nil
	case 3:
		return HelperMissing, nil
	default:
		return HelperUnavailable, ErrService
	}
}

func gr55SMResponds(obj objc.ID, sel objc.SEL) bool {
	return obj != 0 && objc.Send[bool](obj, objc.RegisterName("respondsToSelector:"), sel)
}

func gr55SMDaemon() objc.ID {
	class := gr55SMClass("SMAppService")
	factory := objc.RegisterName("daemonServiceWithPlistName:")
	if !gr55SMResponds(class, factory) {
		return 0
	}
	service := class.Send(factory, gr55SMString(gr55SMPlist))
	if !gr55SMResponds(service, objc.RegisterName("status")) {
		return 0
	}
	return service
}

func (api *gr55SMAPI) register(ctx context.Context, service objc.ID) (HelperState, error) {
	register := objc.RegisterName("registerAndReturnError:")
	if !gr55SMResponds(service, register) {
		return HelperUnavailable, ErrService
	}
	if err := ctx.Err(); err != nil {
		return HelperUnavailable, err
	}
	var failure objc.ID
	ok := objc.Send[bool](service, register, &failure)
	if err := ctx.Err(); err != nil {
		return HelperUnavailable, err
	}
	// Refresh even on failure (e.g. consent denied or another process
	// registered). Preserve the failed operation independently of the status.
	status := int64(service.Send(objc.RegisterName("status")))
	return gr55SMRegistered(status, ok && failure == 0, api.errorCode(failure))
}

func (api *gr55SMAPI) errorCode(failure objc.ID) int64 {
	if failure != 0 {
		domain := failure.Send(objc.RegisterName("domain"))
		for _, known := range api.domains {
			if objc.Send[bool](known, objc.RegisterName("isEqual:"), domain) {
				return int64(failure.Send(objc.RegisterName("code")))
			}
		}
	}
	return 0
}

func gr55SMRegistered(status int64, ok bool, code int64) (HelperState, error) {
	state, err := gr55SMStatus(status)
	if !ok {
		switch code {
		case 3: // kSMErrorInvalidSignature
			return HelperUntrusted, ErrComponent
		case 4, 11: // kSMErrorAuthorizationFailure, kSMErrorLaunchDeniedByUser
			return state, ErrPermission
		case 5, 6, 8, 10: // invalid tool, missing job or invalid/missing plist
			return HelperMissing, ErrComponent
		default:
			return state, ErrService
		}
	}
	if err != nil || (state != HelperEnabled && state != HelperNeedsApproval) {
		return state, ErrService
	}
	return state, nil
}

func gr55SMSettings(ctx context.Context) error {
	class := gr55SMClass("SMAppService")
	open := objc.RegisterName("openSystemSettingsLoginItems")
	queue := gr55SMClass("NSOperationQueue").Send(objc.RegisterName("mainQueue"))
	if !gr55SMResponds(class, open) || queue == 0 {
		return ErrService
	}
	// No worker-owned objects cross threads. The main queue copies the block.
	// The void API has no completion result and changes no approval state here.
	block := objc.NewBlock(func(objc.Block) { class.Send(open) })
	defer block.Release()
	if err := ctx.Err(); err != nil {
		return err
	}
	queue.Send(objc.RegisterName("addOperationWithBlock:"), block)
	return nil
}
