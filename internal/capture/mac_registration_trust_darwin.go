//go:build darwin

package capture

import (
	"strings"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// All CF Create/Copy results are owned by the caller. NSString, NSData,
// NSURL and NSDictionary are toll-free bridged to their CoreFoundation types.
type gr55SMAPI struct {
	release     func(objc.ID)
	self        func(uint32, *objc.ID) int32
	path        func(objc.ID, uint32, *objc.ID) int32
	static      func(objc.ID, uint32, *objc.ID) int32
	requirement func(objc.ID, uint32, *objc.ID) int32
	checkLive   func(objc.ID, uint32, objc.ID) int32
	checkStatic func(objc.ID, uint32, objc.ID) int32
	info        func(objc.ID, uint32, *objc.ID) int32
	resource    func(objc.ID, objc.ID, objc.ID, uint32) int32
	teamKey     objc.ID
	domains     []objc.ID
}

// Resolve only on supported systems, and keep frameworks loaded for the
// lifetime of the registered functions and any queued main-thread calls.
var gr55SMLoad = sync.OnceValue(func() *gr55SMAPI {
	const frameworks = "/System/Library/Frameworks/"
	var security, service uintptr
	for _, name := range []string{"Foundation", "ServiceManagement", "Security"} {
		lib, err := purego.Dlopen(frameworks+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return nil
		}
		switch name {
		case "Security":
			security = lib
		case "ServiceManagement":
			service = lib
		}
	}
	api := &gr55SMAPI{}
	for name, fn := range map[string]any{
		"CFRelease":                      &api.release,
		"SecCodeCopySelf":                &api.self,
		"SecCodeCopyPath":                &api.path,
		"SecStaticCodeCreateWithPath":    &api.static,
		"SecRequirementCreateWithString": &api.requirement,
		"SecCodeCheckValidity":           &api.checkLive,
		"SecStaticCodeCheckValidity":     &api.checkStatic,
		"SecCodeCopySigningInformation":  &api.info,
		"SecCodeValidateFileResource":    &api.resource,
	} {
		addr, err := purego.Dlsym(security, name)
		if err != nil {
			return nil
		}
		purego.RegisterFunc(fn, addr)
	}
	// The exported constant is a pointer to a CFStringRef, not a function.
	addr, err := purego.Dlsym(purego.RTLD_DEFAULT, "dlsym")
	if err != nil {
		return nil
	}
	var symbol func(uintptr, string) *objc.ID
	purego.RegisterFunc(&symbol, addr)
	key := symbol(security, "kSecCodeInfoTeamIdentifier")
	if key == nil || *key == 0 {
		return nil
	}
	api.teamKey = *key
	// SMAppServiceErrorDomain is only exported starting in macOS 15.
	for _, name := range []string{"SMAppServiceErrorDomain", "kSMErrorDomainFramework"} {
		if domain := symbol(service, name); domain != nil && *domain != 0 {
			api.domains = append(api.domains, *domain)
		}
	}
	return api
})

func gr55SMClass(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func gr55SMString(s string) objc.ID {
	return gr55SMClass("NSString").Send(objc.RegisterName("stringWithUTF8String:"), s)
}

func gr55SMText(s objc.ID) string {
	return objc.Send[string](s, objc.RegisterName("UTF8String"))
}

func gr55SMEqual(value objc.ID, want string) bool {
	return objc.Send[bool](gr55SMString(want), objc.RegisterName("isEqual:"), value)
}

func gr55SMTeamID(team string) bool {
	return len(team) == 10 && strings.Trim(team, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") == ""
}

func (api *gr55SMAPI) team(code objc.ID) string {
	const signingInformation = 1 << 1
	var info objc.ID
	if api.info(code, signingInformation, &info) != 0 || info == 0 {
		return ""
	}
	defer api.release(info)
	value := info.Send(objc.RegisterName("objectForKey:"), api.teamKey)
	team := gr55SMText(value)
	if !gr55SMTeamID(team) || !gr55SMEqual(value, team) {
		return ""
	}
	return team
}

func (api *gr55SMAPI) atPath(code objc.ID, want string) bool {
	var url objc.ID
	if api.path(code, 0, &url) != 0 || url == 0 {
		return false
	}
	defer api.release(url)
	return gr55SMEqual(url.Send(objc.RegisterName("path")), want)
}

func (api *gr55SMAPI) verify(root, plist string) bool {
	const (
		noNetwork = 1 << 29 // kSecCSNoNetworkAccess
		// Check all architectures, nested code, strict resource seals and symlinks.
		strict = noNetwork | 1<<0 | 1<<3 | 1<<4 | 1<<7
	)
	var self objc.ID
	if api.self(0, &self) != 0 || self == 0 {
		return false
	}
	defer api.release(self)
	if api.checkLive(self, noNetwork, 0) != 0 || !api.atPath(self, root) {
		return false
	}
	team := api.team(self)
	if team == "" {
		return false
	}

	// Never derive either executable path or a requirement from the plist.
	// Validate the actual process as well as the complete on-disk bundle.
	for _, id := range []string{gr55SMDesktop, gr55SMLabel} {
		path := root
		if id == gr55SMLabel {
			path += "/" + gr55SMProgram
		}
		url := gr55SMClass("NSURL").Send(objc.RegisterName("fileURLWithPath:"), gr55SMString(path))
		var code, req objc.ID
		if url == 0 || api.static(url, 0, &code) != 0 || code == 0 {
			return false
		}
		defer api.release(code)
		expr := `anchor apple generic and identifier "` + id + `" and certificate leaf[subject.OU] = "` + team + `"`
		if api.requirement(gr55SMString(expr), 0, &req) != 0 || req == 0 {
			return false
		}
		defer api.release(req)
		if !api.atPath(code, path) || api.checkStatic(code, strict, req) != 0 || api.team(code) != team {
			return false
		}
		if id == gr55SMDesktop {
			if api.checkLive(self, noNetwork, req) != 0 {
				return false
			}
			// SecCodeValidateFileResource takes a path relative to Contents.
			data := gr55SMClass("NSData").Send(objc.RegisterName("dataWithBytes:length:"), []byte(plist), len(plist))
			if data == 0 || api.resource(code, gr55SMString(gr55SMResource), data, 0) != 0 || !gr55SMValidPlist(data) {
				return false
			}
		}
	}
	return true
}
