package core

import (
	"errors"
	"os"
	"structs"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// sfRestricted marks files covered by System Integrity Protection.
const sfRestricted = 0x00080000

func systemProtected(p string) bool {
	st, err := os.Lstat(p)
	if err != nil {
		return false
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	return ok && s.Flags&sfRestricted != 0
}

// sfDataless marks files whose contents are only in the cloud.
const sfDataless = 0x40000000

func dataless(info os.FileInfo) bool {
	s, ok := info.Sys().(*syscall.Stat_t)
	return ok && s.Flags&sfDataless != 0
}

func sel(name string) objc.SEL  { return objc.RegisterName(name) }
func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
func nsString(s string) objc.ID { return class("NSString").Send(sel("stringWithUTF8String:"), s) }
func framework(name string) (uintptr, error) {
	return purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_GLOBAL|purego.RTLD_LAZY)
}

// PoliteQuit sends the same request as choosing Quit from the app's menu, so
// the app can still offer to save open documents.
func PoliteQuit(pid int) error {
	if _, err := framework("AppKit"); err != nil {
		return err
	}
	app := class("NSRunningApplication").Send(sel("runningApplicationWithProcessIdentifier:"), int32(pid))
	if app == 0 || !objc.Send[bool](app, sel("terminate")) {
		return errors.New("not an app that can be asked to quit")
	}
	return nil
}

// programOf returns the file that a process runs.
func programOf(pid int) string {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		return ""
	}
	call, err := purego.Dlsym(lib, "proc_pidpath")
	if err != nil {
		return ""
	}
	buf := make([]byte, 4096) // the most it accepts
	n, _, _ := purego.SyscallN(call, uintptr(pid), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if int32(n) <= 0 || int(n) > len(buf) {
		return ""
	}
	return string(buf[:n])
}

// NativeIcon has macOS draw an app's icon and returns it as PNG.
func NativeIcon(path string) ([]byte, error) {
	if _, err := framework("AppKit"); err != nil {
		return nil, err
	}
	icon := class("NSWorkspace").Send(sel("sharedWorkspace")).Send(sel("iconForFile:"), nsString(path))
	if icon == 0 {
		return nil, errors.New("no icon")
	}
	want := struct {
		_          structs.HostLayout
		x, y, w, h float64
	}{w: 256, h: 256}
	img := icon.Send(sel("CGImageForProposedRect:context:hints:"), unsafe.Pointer(&want), objc.ID(0), objc.ID(0))
	if img == 0 {
		return nil, errors.New("no picture")
	}
	rep := class("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithCGImage:"), img)
	const pngType = 4
	data := rep.Send(sel("representationUsingType:properties:"), uint(pngType), class("NSDictionary").Send(sel("dictionary")))
	if data == 0 {
		return nil, errors.New("no data")
	}
	n := objc.Send[uint](data, sel("length"))
	out := make([]byte, n)
	if n > 0 {
		data.Send(sel("getBytes:length:"), unsafe.Pointer(&out[0]), n)
	}
	return out, nil
}

// Available is the free space of a disk as Finder and System Settings count
// it: with what macOS would clear by itself.
func Available(path string) (int64, error) {
	if _, err := framework("Foundation"); err != nil {
		return 0, err
	}
	key := nsString("NSURLVolumeAvailableCapacityForImportantUsageKey")
	url := class("NSURL").Send(sel("fileURLWithPath:"), nsString(path))
	var value objc.ID
	if !objc.Send[bool](url, sel("getResourceValue:forKey:error:"), unsafe.Pointer(&value), key, uintptr(0)) || value == 0 {
		return 0, errors.New("unknown")
	}
	return objc.Send[int64](value, sel("longLongValue")), nil
}

// OriginalPath finds the real place of an app that macOS runs from a hidden copy.
func OriginalPath(app string) (string, error) {
	lib, err := framework("Security")
	if err != nil {
		return "", err
	}
	addr, err := purego.Dlsym(lib, "SecTranslocateCreateOriginalPathForURL")
	if err != nil {
		return "", err
	}
	if _, err := framework("Foundation"); err != nil {
		return "", err
	}
	var find func(url objc.ID, err uintptr) objc.ID
	purego.RegisterFunc(&find, addr)
	real := find(class("NSURL").Send(sel("fileURLWithPath:"), nsString(app)), 0)
	if real == 0 {
		return "", errors.New("unknown")
	}
	return objc.Send[string](real.Send(sel("path")), sel("UTF8String")), nil
}

// TrashItem moves a file to the Trash the way Finder does and returns where
// it is now. It must not be used on links to folders.
func TrashItem(path string) (string, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("a link")
	}
	if _, err := framework("Foundation"); err != nil {
		return "", err
	}
	url := class("NSURL").Send(sel("fileURLWithPath:isDirectory:"), nsString(path), st.IsDir())
	var to, fault objc.ID
	if !objc.Send[bool](class("NSFileManager").Send(sel("defaultManager")), sel("trashItemAtURL:resultingItemURL:error:"),
		url, unsafe.Pointer(&to), unsafe.Pointer(&fault)) {
		if fault != 0 {
			return "", errors.New(objc.Send[string](fault.Send(sel("localizedDescription")), sel("UTF8String")))
		}
		return "", errors.New("macOS did not move it")
	}
	if to == 0 {
		return "", nil
	}
	return objc.Send[string](to.Send(sel("path")), sel("UTF8String")), nil
}
