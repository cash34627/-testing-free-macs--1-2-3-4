package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Category string

const (
	CatApp        Category = "app"
	CatData       Category = "data"
	CatSettings   Category = "settings"
	CatCache      Category = "cache"
	CatLogs       Category = "logs"
	CatBackground Category = "background"
	CatPlugin     Category = "plugin"
	CatOther      Category = "other"
)

// location is a directory whose direct children may belong to an app.
type location struct {
	dir      string
	cat      Category
	names    bool // children may be named after the app rather than its identifier
	vendors  bool // children may be vendor folders holding one folder per product
	launchd  bool
	sandbox  bool // children may be UUID-named containers
	receipts bool // installers place standalone files here
	bundles  bool // children are plug-ins with identifiers of their own
	pointer  bool // children are small files naming a program to run
}

func (e *Env) locations() []location {
	var ls []location
	for _, base := range []string{e.Lib(), e.P("/Library")} {
		at := func(p string) string { return filepath.Join(base, p) }
		ls = append(ls,
			location{dir: at("Application Support"), cat: CatData, names: true, vendors: true},
			location{dir: at("Caches"), cat: CatCache, names: true, vendors: true},
			location{dir: at("Logs"), cat: CatLogs, names: true, vendors: true},
			location{dir: at("Logs/DiagnosticReports"), cat: CatLogs},
			location{dir: at("Preferences"), cat: CatSettings, names: true},
			location{dir: at("LaunchAgents"), cat: CatBackground, launchd: true},
		)
		for _, p := range []string{"Services", "QuickLook", "PreferencePanes", "Internet Plug-Ins", "Screen Savers",
			"Input Methods", "Spotlight", "Audio/Plug-Ins/Components", "Audio/Plug-Ins/VST", "Audio/Plug-Ins/VST3", "Audio/Plug-Ins/HAL",
			"Audio/Plug-Ins/CLAP", "Audio/MIDI Drivers", "Audio/Presets", "Address Book Plug-Ins", "Automator", "ColorPickers",
			"Contextual Menu Items", "CoreMediaIO/Plug-Ins/DAL", "Extensions", "Frameworks", "Image Capture/Devices",
			"Keyboard Layouts", "Mail/Bundles", "Printers", "Scripting Additions", "Widgets", "Compositions", "Filesystems"} {
			ls = append(ls, location{dir: at(p), cat: CatPlugin, names: true, receipts: true, bundles: true})
		}
	}
	ls = append(ls,
		location{dir: e.Lib("Containers"), cat: CatData, sandbox: true},
		location{dir: e.Lib("Group Containers"), cat: CatData, sandbox: true},
		location{dir: e.Lib("Application Scripts"), cat: CatData},
		location{dir: e.Lib("Preferences/ByHost"), cat: CatSettings},
		location{dir: e.Lib("SyncedPreferences"), cat: CatSettings},
		location{dir: e.Lib("Saved Application State"), cat: CatSettings},
		location{dir: e.Lib("Autosave Information"), cat: CatSettings},
		location{dir: e.Lib("HTTPStorages"), cat: CatCache},
		location{dir: e.Lib("WebKit"), cat: CatCache},
		location{dir: e.Lib("Cookies"), cat: CatSettings},
		location{dir: e.Lib("Application Support/CrashReporter"), cat: CatLogs},
		location{dir: e.Lib("Application Support/com.apple.sharedfilelist/com.apple.LSSharedFileList.ApplicationRecentDocuments"), cat: CatSettings},
		location{dir: e.P("/Library/LaunchDaemons"), cat: CatBackground, launchd: true},
		location{dir: e.P("/Library/PrivilegedHelperTools"), cat: CatBackground},
		location{dir: e.P("/Library/Fonts"), cat: CatPlugin, receipts: true},
		location{dir: e.P("/Library/StartupItems"), cat: CatBackground, names: true},
		location{dir: e.P("/Library/Google/Chrome/NativeMessagingHosts"), cat: CatOther, pointer: true},
		location{dir: e.P("/private/etc/paths.d"), cat: CatOther, names: true, pointer: true},
		location{dir: e.P("/private/etc/manpaths.d"), cat: CatOther, names: true, pointer: true},
		location{dir: e.P("/private/tmp"), cat: CatCache, names: true},
		location{dir: e.P("/private/var/tmp"), cat: CatCache, names: true},
		location{dir: e.P("/Users/Shared"), cat: CatOther, names: true},
	)
	for _, browser := range []string{"Google/Chrome", "Google/Chrome Beta", "Google/Chrome Canary", "Chromium", "Microsoft Edge",
		"BraveSoftware/Brave-Browser", "Mozilla", "Vivaldi", "Arc/User Data", "com.operasoftware.Opera", "zen"} {
		for _, base := range []string{e.Lib("Application Support"), e.P("/Library/Application Support")} {
			ls = append(ls, location{dir: filepath.Join(base, browser, "NativeMessagingHosts"), cat: CatOther, pointer: true})
		}
	}
	for _, d := range e.tempDirs() {
		ls = append(ls, location{dir: d, cat: CatCache})
	}
	return ls
}

// tempDirs are the per-user cache and temp folders macOS hides in /var/folders.
func (e *Env) tempDirs() []string {
	e.tempOnce.Do(func() {
		for _, key := range []string{"DARWIN_USER_CACHE_DIR", "DARWIN_USER_TEMP_DIR"} {
			b, err := e.Run("/usr/bin/getconf", key)
			if err != nil {
				continue
			}
			p, err := filepath.EvalSymlinks(strings.TrimSpace(string(b)))
			if err == nil && inside(p, e.P("/private/var/folders")) {
				e.temps = append(e.temps, p)
			}
		}
	})
	return e.temps
}

// binDirs are where terminal commands, manual pages and completions live.
func (e *Env) binDirs() []string {
	out := []string{filepath.Join(e.Home, ".local/bin"), filepath.Join(e.Home, "bin")}
	for _, base := range []string{"/usr/local", "/opt/homebrew"} {
		for _, d := range []string{"bin", "sbin", "lib", "libexec", "opt", "include", "share/man/man1", "share/man/man5", "share/man/man8",
			"share/zsh/site-functions", "share/bash-completion/completions", "etc/bash_completion.d", "share/fish/vendor_completions.d"} {
			out = append(out, e.P(filepath.Join(base, d)))
		}
	}
	return out
}

func (e *Env) receiptDir() string { return e.P("/private/var/db/receipts") }

// deepRoots may be searched to any depth, but only for files that carry the
// app's full identifier in their own name.
func (e *Env) deepRoots() []string {
	return []string{e.Lib("Application Support"), e.Lib("Caches"), e.Lib("Logs"), e.Lib("Preferences"), e.Lib("Metadata"),
		e.P("/Library/Application Support"), e.P("/Library/Caches"), e.P("/Library/Logs"), e.P("/Library/Preferences"),
		e.P("/Users/Shared"), e.P("/usr/local"), e.P("/opt"), e.P("/private/var/log"), e.P("/private/var/root/Library"),
		filepath.Join(e.Home, ".config"), filepath.Join(e.Home, ".cache"), filepath.Join(e.Home, ".local")}
}

func (e *Env) caskrooms() []string {
	return []string{e.P("/opt/homebrew/Caskroom"), e.P("/usr/local/Caskroom")}
}

func (e *Env) dotDirs() []string {
	return []string{e.Home, filepath.Join(e.Home, ".config"), filepath.Join(e.Home, ".cache"), filepath.Join(e.Home, ".local/share")}
}

// untouchable names are never removed, whatever the evidence says.
var untouchable = map[string]bool{}

func init() {
	for _, n := range strings.Fields(`
		apple addressbook callhistorydb callhistorytransactions clouddocs dock icloud knowledge mobilesync
		syncservices crashreporter extirpate extirpate.noindex byhost diagnosticreports preferences containers
		accountsd accounts animoji appstore assistant callhistory cloudkit configurationprofiles contactsd controlcenter
		coreservices differentialprivacy diskimages facetime familycircle fileprovider fontregistry geoservices homeenergyd
		homekit icdd identityservices identityservicesd intents intelligenceplatform itunescloud keyboardservices keychains
		launchservices locationaccessstored mail messages metadata networkserviceproxy passes passkit personalizationportrait
		photolibrary privacypreservingmeasurement safari sesstorage sharing siri spotlight stickersd suggestions tipsd tcc
		translation transparencyd trial videosubscriptionsd weather biome duetexpertcenter
		.globalpreferences.plist .globalpreferences_m.plist loginwindow.plist audio
		.ssh .gnupg .aws .kube .trash .config .local .cache .git .gitconfig .zshrc .zprofile .zsh_history
		.zsh_sessions .bashrc .bash_profile .profile .cups .ds_store .localized .cfusertextencoding`) {
		untouchable[n] = true
	}
}

// partOfMac are parts of macOS that go by the names of the projects they come
// from, and Extirpate itself, which has a way of its own to be uninstalled.
var partOfMac = []string{"org.cups", "org.apache", "org.ntp", "org.net-snmp", "org.postfix", "org.openldap", "org.x.org", "com.openssh", "com.vix.cron",
	"org.webkit", "org.isc", "org.freeradius", "org.swift.swiftpm", "app.extirpate"}

func ofMac(ident string) bool {
	for _, id := range partOfMac {
		if ident == id || strings.HasPrefix(ident, id+".") {
			return true
		}
	}
	return false
}

// Allowed is the last line of defence. Every path passes through it directly
// before being moved, both here and again inside the administrator helper, so
// a mistake in matching cannot reach a folder that is not an app's to lose.
func (e *Env) Allowed(p string, ids []string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return fmt.Errorf("%q is not a plain absolute path", p)
	}
	st, err := os.Lstat(p)
	if err == nil && systemProtected(p) {
		return errors.New("protected by macOS")
	}
	parent, base := filepath.Dir(p), strings.ToLower(filepath.Base(p))
	if real, rerr := filepath.EvalSymlinks(parent); rerr != nil || real != parent {
		return errors.New("its folder is reached through a link")
	}
	if untouchable[base] {
		return errors.New("macOS or other software relies on it")
	}
	kind, id := bestID(identity(base), ids)
	if strings.Contains(base, "com.apple.") && !(kind != noMatch && strings.HasPrefix(strings.ToLower(id), "com.apple.")) {
		return errors.New("belongs to macOS")
	}
	if kind == noMatch && ofMac(identity(base)) {
		return errors.New("macOS or other software relies on it")
	}
	for _, d := range e.appDirs() {
		if inside(p, d) && strings.HasSuffix(base, ".app") && strings.Count(strings.TrimPrefix(p, d+"/"), "/") < 3 {
			if strings.Contains(strings.ToLower(parent), ".app") {
				return errors.New("inside another app")
			}
			return nil
		}
	}
	for _, d := range e.binDirs() {
		if parent == d {
			if err == nil && st.Mode()&os.ModeSymlink == 0 && !startsApp(p) {
				return errors.New("a command that does not belong to an app")
			}
			return nil
		}
	}
	for _, d := range e.caskrooms() {
		if parent == d {
			return nil
		}
	}
	for _, d := range []string{"Cask", "downloads"} { // installers that can be downloaded again
		if parent == e.Lib("Caches", "Homebrew", d) && strings.Contains(base, "--") && (err != nil || !st.IsDir()) {
			return nil
		}
	}
	if parent == e.Lib() && libraryTools[fold(base)] {
		return nil
	}
	for _, d := range e.dotDirs() {
		if parent == d {
			if d == e.Home && e.isStrayCopy(p) {
				break
			}
			if d == e.Home && !strings.HasPrefix(base, ".") {
				return errors.New("personal folder")
			}
			return nil
		}
	}
	for _, l := range e.locations() {
		if parent == l.dir {
			return nil
		}
		if l.vendors && filepath.Dir(parent) == l.dir {
			v := strings.ToLower(filepath.Base(parent))
			if !untouchable[v] && !strings.HasPrefix(v, "com.apple.") {
				return nil
			}
		}
	}
	if parent == e.receiptDir() && (strings.HasSuffix(base, ".bom") || strings.HasSuffix(base, ".plist")) {
		return nil
	}
	if parent == filepath.Join(e.Home, "Downloads") && isInstaller(base) {
		return nil
	}
	if e.isStrayCopy(p) && (err != nil || containsFold(ids, bundleIDOf(p))) {
		return nil
	}
	if kind != noMatch && strings.Count(id, ".") >= 2 && !strings.Contains(strings.ToLower(parent), "/com.apple.") {
		for _, d := range e.deepRoots() {
			if inside(p, d) && strings.Count(strings.TrimPrefix(p, d), "/") <= 9 {
				return nil
			}
		}
	}
	if inside(p, e.P("/Users/Shared")) && strings.HasSuffix(base, ".app") && !strings.Contains(strings.ToLower(parent), ".app") {
		return nil
	}
	return errors.New("outside the folders apps are allowed to use")
}

// personalDirs are the person's own folders, where some apps also put theirs.
func (e *Env) personalDirs() []string {
	out := []string{e.Home}
	for _, d := range []string{"Documents", "Desktop", "Downloads", "Movies", "Music", "Pictures", "Public"} {
		out = append(out, filepath.Join(e.Home, d))
	}
	return out
}

func (e *Env) isPersonal(p string) bool {
	parent, base := filepath.Dir(p), strings.ToLower(filepath.Base(p))
	for _, d := range e.personalDirs() {
		if parent == d {
			return !strings.HasPrefix(base, ".") && (d != e.Home || !standard[base]) && e.Removable(p) == nil
		}
	}
	return false
}

// isStrayCopy matches app bundles in the home folder outside Library, such as
// a second copy left in Downloads.
func (e *Env) isStrayCopy(p string) bool {
	if !strings.HasSuffix(strings.ToLower(p), ".app") {
		return false
	}
	base := e.Home
	if !inside(p, e.Home) {
		if base = e.otherDisk(p); base == "" && !e.ownFolder(p) {
			return false
		}
	} else if inside(p, e.Lib()) {
		return false
	}
	rel := strings.ToLower(strings.TrimPrefix(p, base))
	return !strings.Contains(rel, "/.") && !strings.Contains(rel, ".app/")
}

// ownFolder reports whether a path is in a folder that someone made at the top
// of the startup disk, rather than in one of those macOS comes with.
func (e *Env) ownFolder(p string) bool {
	rel := strings.TrimPrefix(p, strings.TrimSuffix(e.Root, "/")+"/")
	top, _, _ := strings.Cut(strings.ToLower(rel), "/")
	switch top {
	case "system", "library", "applications", "users", "volumes", "usr", "bin", "sbin", "private", "opt", "cores", "dev", "etc", "tmp", "var", "home", "net", "nix":
		return false
	}
	return rel != p
}

// otherDisk returns the folder of the external disk that an app is on, if it
// is one where apps can be removed: not a disk image, and not a backup.
func (e *Env) otherDisk(p string) string {
	vols := e.P("/Volumes")
	if !inside(p, vols) {
		return ""
	}
	name, rest, _ := strings.Cut(strings.TrimPrefix(p, vols+"/"), "/")
	low := strings.ToLower(rest)
	vol := filepath.Join(vols, name)
	if strings.Contains(low, ".backupdb") || strings.Contains(strings.ToLower(name), "timemachine") || strings.HasPrefix(low, "system/") || exists(filepath.Join(vol, ".timemachine")) ||
		!e.Writable(filepath.Dir(p)) {
		return ""
	}
	return vol
}

func (e *Env) diskOf(p string) string {
	if d := e.otherDisk(p); d != "" {
		return filepath.Base(d)
	}
	return ""
}

func bundleIDOf(p string) string {
	if a := LoadApp(p); a != nil {
		return a.BundleID
	}
	return ""
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if s != "" && strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func isInstaller(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".dmg", ".pkg", ".mpkg":
		return true
	}
	return false
}

// startsApp recognises the short scripts some apps install as commands.
func startsApp(p string) bool {
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return false
	}
	b, _ := os.ReadFile(p)
	return strings.HasPrefix(string(b), "#!") && strings.Contains(string(b), ".app/")
}
