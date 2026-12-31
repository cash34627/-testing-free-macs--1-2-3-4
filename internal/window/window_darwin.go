package window

import (
	"encoding/json"
	"errors"
	"structs"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type point struct {
	_    structs.HostLayout
	X, Y float64
}
type size struct {
	_    structs.HostLayout
	W, H float64
}
type rect struct {
	_      structs.HostLayout
	Origin point
	Size   size
}

func box(x, y, w, h float64) rect { return rect{Origin: point{X: x, Y: y}, Size: size{W: w, H: h}} }

func sel(name string) objc.SEL  { return objc.RegisterName(name) }
func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
func has(name string) bool      { return objc.GetClass(name) != 0 }
func str(s string) objc.ID      { return class("NSString").Send(sel("stringWithUTF8String:"), s) }
func can(o objc.ID, name string) bool {
	return objc.Send[bool](o, sel("respondsToSelector:"), sel(name))
}

const (
	titled, closable, miniaturizable, resizable = 1, 2, 4, 8
	fullSizeContent                             = 1 << 15
	buffered                                    = 2
	stretchW, stretchRight, stretchH            = 2, 4, 16 // what may grow
	stretchBelow                                = 8
	commandKey, optionKey                       = 1 << 20, 1 << 19
	terminateCancel, terminateNow               = 0, 1
	above                                       = 1

	// The same measures as in style.css.
	sidebar, gap, radius, grip = 224.0, 8.0, 18.0, 44.0
)

var app, page objc.ID

// tell hands a message to the page. Main thread only.
func tell(message map[string]string) {
	if page == 0 {
		return
	}
	b, _ := json.Marshal(message)
	page.Send(sel("evaluateJavaScript:completionHandler:"), str("receive("+string(b)+")"), objc.ID(0))
}

// Quit ends the app. It may be called from any thread.
func Quit() {
	if app != 0 {
		app.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("terminate:"), objc.ID(0), false)
	}
}

// Run opens the window and blocks until the app quits. It must be called on
// the main thread.
func Run(o Options) error {
	for _, f := range []string{"Cocoa", "WebKit"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+f+".framework/"+f, purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			return err
		}
	}
	class("NSAutoreleasePool").Send(sel("new"))
	app = class("NSApplication").Send(sel("sharedApplication"))
	app.Send(sel("setActivationPolicy:"), 0)

	command := func(name string) objc.MethodDef {
		return objc.MethodDef{Cmd: sel(name + ":"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { tell(map[string]string{"command": name}) }}
	}
	delegateClass, err := objc.RegisterClass("ExtirpateDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("applicationShouldTerminateAfterLastWindowClosed:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return true }},
		{Cmd: sel("applicationSupportsSecureRestorableState:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return true }},
		{Cmd: sel("applicationShouldTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) uint {
			if o.Busy() {
				return terminateCancel // never stop between two files
			}
			return terminateNow
		}},
		{Cmd: sel("windowShouldClose:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return !o.Busy() }},
		{Cmd: sel("application:openFiles:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, files objc.ID) {
			if objc.Send[uint](files, sel("count")) > 0 {
				path := objc.Send[string](files.Send(sel("objectAtIndex:"), uint(0)), sel("UTF8String"))
				o.Open(path)
				tell(map[string]string{"open": path})
			}
			app.Send(sel("replyToOpenOrPrint:"), uint(0))
		}},
		// macOS may end the page's process when memory is short, which would
		// leave an empty window.
		{Cmd: sel("webViewWebContentProcessDidTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, page objc.ID) { page.Send(sel("reload")) }},
		command("find"), command("rescan"), command("settings"), command("uninstall"),
	})
	if err != nil {
		return err
	}
	delegate := objc.ID(delegateClass).Send(sel("new"))
	app.Send(sel("setDelegate:"), delegate)
	app.Send(sel("setMainMenu:"), menuBar(o.Title, delegate))

	const w, h = 1240.0, 820.0
	win := class("NSWindow").Send(sel("alloc")).Send(sel("initWithContentRect:styleMask:backing:defer:"),
		box(0, 0, w, h), uint(titled|closable|miniaturizable|resizable|fullSizeContent), uint(buffered), false)
	if win == 0 {
		return errors.New("could not create a window")
	}
	win.Send(sel("setTitle:"), str(o.Title))
	win.Send(sel("setReleasedWhenClosed:"), false)
	win.Send(sel("setDelegate:"), delegate)
	win.Send(sel("setContentMinSize:"), size{W: 880, H: 580})
	win.Send(sel("setTitlebarAppearsTransparent:"), true)
	win.Send(sel("setTitleVisibility:"), 1) // hidden
	const fullScreenNone = 1 << 9
	win.Send(sel("setCollectionBehavior:"), uint(fullScreenNone))
	// An empty toolbar gives the title bar the height that centres the three
	// window buttons in the sidebar's top edge.
	bar := class("NSToolbar").Send(sel("alloc")).Send(sel("initWithIdentifier:"), str("main"))
	bar.Send(sel("setShowsBaselineSeparator:"), false)
	win.Send(sel("setToolbar:"), bar)
	win.Send(sel("setToolbarStyle:"), 3)           // unified
	win.Send(sel("setTitlebarSeparatorStyle:"), 1) // none

	root := class("NSView").Send(sel("alloc")).Send(sel("initWithFrame:"), box(0, 0, w, h))
	win.Send(sel("setContentView:"), root)
	look := materials(root, w, h)

	config := class("WKWebViewConfiguration").Send(sel("new"))
	config.Send(sel("setWebsiteDataStore:"), class("WKWebsiteDataStore").Send(sel("nonPersistentDataStore")))
	view := class("WKWebView").Send(sel("alloc")).Send(sel("initWithFrame:configuration:"), box(0, 0, w, h), config)
	if view == 0 {
		return errors.New("could not create a web view")
	}
	view.Send(sel("setNavigationDelegate:"), delegate)
	// Without its own background, the page lets the materials show through.
	view.Send(sel("setValue:forKey:"), class("NSNumber").Send(sel("numberWithBool:"), false), str("drawsBackground"))
	view.Send(sel("setAutoresizingMask:"), uint(stretchW|stretchH))
	root.Send(sel("addSubview:"), view)
	page = view

	gripClass, err := objc.RegisterClass("ExtirpateGrip", objc.GetClass("NSView"), nil, nil, []objc.MethodDef{
		{Cmd: sel("mouseDownCanMoveWindow"), Fn: func(_ objc.ID, _ objc.SEL) bool { return true }},
		{Cmd: sel("acceptsFirstMouse:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return true }},
		{Cmd: sel("mouseDown:"), Fn: func(_ objc.ID, _ objc.SEL, event objc.ID) {
			if objc.Send[int](event, sel("clickCount")) == 2 {
				win.Send(sel("performZoom:"), objc.ID(0))
				return
			}
			win.Send(sel("performWindowDragWithEvent:"), event)
		}},
	})
	if err != nil {
		return err
	}
	handle := objc.ID(gripClass).Send(sel("alloc")).Send(sel("initWithFrame:"), box(0, h-grip, w, grip))
	handle.Send(sel("setAutoresizingMask:"), uint(stretchW|stretchBelow))
	root.Send(sel("addSubview:"), handle)

	url := class("NSURL").Send(sel("URLWithString:"), str(o.Address(look)))
	view.Send(sel("loadRequest:"), class("NSURLRequest").Send(sel("requestWithURL:"), url))

	win.Send(sel("center"))
	win.Send(sel("setFrameAutosaveName:"), str("main"))
	win.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	app.Send(sel("activateIgnoringOtherApps:"), true)
	app.Send(sel("run"))
	return nil
}

// materials puts the system's own surfaces behind the page: a soft view of
// what lies under the window and, on macOS 26 and newer, a floating panel of
// Liquid Glass under the sidebar.
func materials(root objc.ID, w, h float64) string {
	const underWindow, behindWindow, followsWindow = 21, 0, 0
	back := class("NSVisualEffectView").Send(sel("alloc")).Send(sel("initWithFrame:"), box(0, 0, w, h))
	back.Send(sel("setMaterial:"), underWindow)
	back.Send(sel("setBlendingMode:"), behindWindow)
	back.Send(sel("setState:"), followsWindow)
	back.Send(sel("setAutoresizingMask:"), uint(stretchW|stretchH))
	root.Send(sel("addSubview:"), back)
	if !has("NSGlassEffectView") {
		return "vibrant"
	}
	panel := class("NSGlassEffectView").Send(sel("alloc")).Send(sel("initWithFrame:"), box(gap, gap, sidebar, h-2*gap))
	if panel == 0 {
		return "vibrant"
	}
	panel.Send(sel("setAutoresizingMask:"), uint(stretchRight|stretchH))
	if can(panel, "setCornerRadius:") {
		panel.Send(sel("setCornerRadius:"), radius)
	}
	root.Send(sel("addSubview:positioned:relativeTo:"), panel, above, back)
	return "glass"
}

func menuBar(title string, delegate objc.ID) objc.ID {
	bar := class("NSMenu").Send(sel("new"))
	menu := func(name string) objc.ID {
		m := class("NSMenu").Send(sel("alloc")).Send(sel("initWithTitle:"), str(name))
		holder := class("NSMenuItem").Send(sel("new"))
		holder.Send(sel("setSubmenu:"), m)
		bar.Send(sel("addItem:"), holder)
		return m
	}
	add := func(m objc.ID, name, action, key string) objc.ID {
		return m.Send(sel("addItemWithTitle:action:keyEquivalent:"), str(name), sel(action), str(key))
	}
	own := func(m objc.ID, name, action, key string) { add(m, name, action, key).Send(sel("setTarget:"), delegate) }
	line := func(m objc.ID) { m.Send(sel("addItem:"), class("NSMenuItem").Send(sel("separatorItem"))) }

	m := menu(title)
	add(m, "About "+title, "orderFrontStandardAboutPanel:", "")
	line(m)
	own(m, "Settings…", "settings:", ",")
	own(m, "Uninstall "+title+"…", "uninstall:", "")
	line(m)
	add(m, "Hide "+title, "hide:", "h")
	add(m, "Hide Others", "hideOtherApplications:", "h").Send(sel("setKeyEquivalentModifierMask:"), uint(commandKey|optionKey))
	line(m)
	add(m, "Quit "+title, "terminate:", "q")

	m = menu("Edit")
	add(m, "Undo", "undo:", "z")
	line(m)
	add(m, "Cut", "cut:", "x")
	add(m, "Copy", "copy:", "c")
	add(m, "Paste", "paste:", "v")
	add(m, "Select All", "selectAll:", "a")
	line(m)
	own(m, "Find", "find:", "f")

	m = menu("View")
	own(m, "Scan Again", "rescan:", "r")

	m = menu("Window")
	add(m, "Minimize", "performMiniaturize:", "m")
	add(m, "Close", "performClose:", "w")
	return bar
}
