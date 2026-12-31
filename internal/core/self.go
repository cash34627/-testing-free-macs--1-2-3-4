package core

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// SelfPart is one line in the list shown before Extirpate removes itself.
type SelfPart struct {
	What string `json:"what"`
	Note string `json:"note,omitempty"`
	Size int64  `json:"size"`
}

// SelfResult says how removing Extirpate went.
type SelfResult struct {
	Left  []string `json:"left"`            // files that would not go
	Stuck string   `json:"stuck,omitempty"` // the app, if macOS kept it
}

func (e *Env) supportDir() string { return e.Lib("Application Support", AppName) }

// ownTraces is what macOS keeps for Extirpate while it runs.
func (e *Env) ownTraces() []string {
	out := []string{e.Lib("Preferences", BundleID+".plist"), e.Lib("Saved Application State", BundleID+".savedState"),
		e.Lib("HTTPStorages", BundleID+".binarycookies"), e.Lib("Cookies", BundleID+".binarycookies")}
	for _, d := range []string{"Caches", "WebKit", "HTTPStorages", "Application Support", "Logs"} {
		out = append(out, e.Lib(d, BundleID))
	}
	for _, d := range e.tempDirs() {
		out = append(out, filepath.Join(d, BundleID))
	}
	reports, _ := filepath.Glob(filepath.Join(e.Lib("Logs/DiagnosticReports"), "extirpate-*.ips"))
	return append(out, reports...)
}

func isOwnApp(p string) bool { return strings.HasSuffix(p, ".app") && bundleIDOf(p) == BundleID }

// OwnApp is where Extirpate really is, also while macOS runs it from the
// hidden read-only copy it makes of apps that were never moved.
func (e *Env) OwnApp() string {
	app := filepath.Dir(filepath.Dir(filepath.Dir(e.Exe)))
	if strings.Contains(app, "/AppTranslocation/") {
		real, _ := e.Run(e.Exe, "__original", app)
		if app = strings.TrimSpace(string(real)); app == "" {
			// macOS mounts such a copy, and names the place it stands for.
			mounts, _ := e.Run("/sbin/mount")
			for _, line := range strings.Split(string(mounts), "\n") {
				if from, to, ok := strings.Cut(line, " on "); ok && strings.Contains(to, "/AppTranslocation/") && isOwnApp(from) {
					app = from
				}
			}
		}
	}
	if !isOwnApp(app) {
		return ""
	}
	return app
}

func (e *Env) ownApps() []string {
	own := e.OwnApp()
	var out []string
	for _, d := range e.appDirs() {
		found, _ := filepath.Glob(filepath.Join(d, AppName+"*.app"))
		for _, p := range found {
			if p != own && isOwnApp(p) {
				out = append(out, p)
			}
		}
	}
	if own != "" {
		out = append(out, own) // last, because it is at work here
	}
	return out
}

// SelfParts lists everything that goes when Extirpate is uninstalled.
func (e *Env) SelfParts() []SelfPart {
	var app, other int64
	for _, p := range e.ownApps() {
		app += DiskUsage(p)
	}
	for _, p := range append(e.ownTraces(), e.recordDir(), e.ledgerFile()) {
		other += DiskUsage(p)
	}
	parts := []SelfPart{{What: "The Extirpate app", Size: app}, {What: "Its lists of apps and sizes", Size: other}}
	if n := e.OldVault(); n > 0 {
		parts = append(parts, SelfPart{What: "Files an earlier version kept", Size: n, Note: "Moved to the Trash first, in case you want something back."})
	}
	return parts
}

// SelfUninstall removes Extirpate and everything it ever stored. What macOS
// writes as the window closes is cleared by a small script that outlives it.
func (e *Env) SelfUninstall() (*SelfResult, error) {
	if len(vaulted(e.userVault())) > 0 || exists(filepath.Dir(e.rootVault())) {
		if err := e.RetireVault(); err != nil {
			return nil, errors.New("Extirpate is still here, because files it kept could not be moved to the Trash: " + err.Error())
		}
	}
	res := &SelfResult{Left: []string{}}
	if err := e.destroy(e.supportDir()); err != nil || exists(e.supportDir()) {
		res.Left = append(res.Left, e.Pretty(e.supportDir()))
	}
	e.Run("/usr/bin/tccutil", "reset", "All", BundleID)
	e.sweepAfterExit()
	res.Stuck = e.RemoveOwnApps()
	return res, nil
}

// RemoveOwnApps deletes the app itself and returns the copy macOS kept, if any.
func (e *Env) RemoveOwnApps() string {
	stuck := ""
	for _, app := range e.ownApps() {
		e.Run(lsregister, "-u", app)
		if !e.removeOwnApp(app) {
			stuck = e.Pretty(app)
		}
	}
	return stuck
}

func (e *Env) removeOwnApp(app string) bool {
	// Renaming comes first: it works for the whole app or changes nothing.
	aside := filepath.Join(filepath.Dir(app), fmt.Sprintf(".extirpate-removed-%d", os.Getpid()))
	if os.Rename(app, aside) == nil {
		if os.RemoveAll(aside) == nil {
			return true
		}
		os.Rename(aside, app)
	}
	// Finder may do what an app may not, and asks for a password if needed.
	e.Run("/usr/bin/osascript", "-e", "on run argv", "-e", "tell application \"Finder\" to delete (POSIX file (item 1 of argv) as alias)", "-e", "end run", app)
	return !exists(app)
}

const sweepScript = `pid=$1; id=$2; shift 2; n=0
while kill -0 "$pid" 2>/dev/null && [ $n -lt 600 ]; do sleep 1; n=$((n + 1)); done
for wait in 1 5; do
  sleep $wait
  /usr/bin/defaults delete "$id"
  for f in "$@"; do rm -rf "$f"; done
done`

func (e *Env) sweepAfterExit() {
	args := append([]string{"-c", sweepScript, "sh", itoa(os.Getpid()), BundleID}, e.ownTraces()...)
	cmd := exec.Command("/bin/sh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	e.Detach(cmd)
}

// Settled reports whether Extirpate is in an Applications folder. Elsewhere,
// macOS runs it from a temporary place where permissions do not stick.
func (e *Env) Settled() bool {
	app := e.OwnApp()
	for _, d := range e.appDirs() {
		if inside(app, d) {
			return true
		}
	}
	return app == "" // not running as an app at all
}

const moveScript = `pid=$1; from=$2; to=$3; n=0
while kill -0 "$pid" 2>/dev/null && [ $n -lt 60 ]; do sleep 1; n=$((n + 1)); done
rm -rf "$from"
/usr/bin/open "$to"`

// Settle moves the app into Applications. The caller quits afterwards, and
// the moved app opens by itself.
func (e *Env) Settle() error {
	from, to := e.OwnApp(), filepath.Join(e.appDirs()[0], AppName+".app")
	if from == "" {
		return errors.New("macOS does not say where the app is. Drag it into Applications in Finder")
	}
	if exists(to) {
		if !isOwnApp(to) {
			return errors.New("something else called Extirpate is in Applications")
		}
		if err := os.RemoveAll(to); err != nil {
			return errors.New("the older version in Applications could not be replaced: " + explain(err))
		}
	}
	if _, err := e.Run("/usr/bin/ditto", from, to); err != nil || !isOwnApp(to) {
		return errors.New("the app could not be copied. Drag it into Applications in Finder")
	}
	// The person already approved this very app; without this macOS would go
	// on running it from a temporary place.
	e.Run("/usr/bin/xattr", "-dr", "com.apple.quarantine", to)
	cmd := exec.Command("/bin/sh", "-c", moveScript, "sh", itoa(os.Getpid()), from, to)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	e.Detach(cmd)
	return nil
}
