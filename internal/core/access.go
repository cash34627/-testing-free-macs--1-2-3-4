package core

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Access says whether macOS lets us see everything: "on", "off", or "unknown"
// when nothing on this Mac could tell. There is no official way to ask, so it
// tries folders that only Full Disk Access opens. One success is proof. The
// privacy database is not enough by itself: macOS 27 moved it out of reach.
func (e *Env) Access() string {
	refused := false
	for _, p := range []string{e.Lib("Safari"), e.Lib("Messages"), e.Lib("Mail"), e.Lib("HomeKit"),
		e.Lib("IdentityServices"), e.Lib("Application Support/com.apple.TCC"), e.P("/Library/Application Support/com.apple.TCC")} {
		_, err := e.ReadDir(p)
		if err == nil {
			return "on"
		}
		refused = refused || errors.Is(err, syscall.EPERM)
	}
	if refused {
		return "off"
	}
	return "unknown"
}

// FullDiskAccess is false only when macOS is known to refuse.
func (e *Env) FullDiskAccess() bool { return e.Access() != "off" }

// AccessFor asks a new process, which macOS judges afresh. This one may have
// been started before the switch was turned on.
func (e *Env) AccessFor() string {
	out, err := e.Run(e.Exe, "__access", "now")
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// RepairAccess clears the old switch. macOS ties it to one exact build of an
// app without a paid certificate: after an update it still looks turned on
// but no longer counts. Trying again puts Extirpate back on the list.
func (e *Env) RepairAccess() error {
	if _, err := e.Run("/usr/bin/tccutil", "reset", "SystemPolicyAllFiles", BundleID); err != nil {
		return err
	}
	e.AccessFor()
	return nil
}

const reopenScript = `pid=$1; n=0
while kill -0 "$pid" 2>/dev/null && [ $n -lt 60 ]; do sleep 1; n=$((n + 1)); done
/usr/bin/open "$2"`

// Reopen starts Extirpate again once the caller has quit.
func (e *Env) Reopen() error {
	app := e.OwnApp()
	if app == "" {
		return errors.New("quit Extirpate and open it again yourself")
	}
	cmd := exec.Command("/bin/sh", "-c", reopenScript, "sh", itoa(os.Getpid()), app)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return e.Detach(cmd)
}

// list reads a folder and remembers it if macOS would not let us look.
func (s *scanner) list(dir string) []os.DirEntry {
	entries, err := s.shared.list(dir)
	if errors.Is(err, syscall.EPERM) {
		s.blocked[dir] = true
	}
	s.looked += len(entries)
	return entries
}

func (s *scanner) hidden() []string {
	out := []string{}
	for d := range s.blocked {
		if !s.blocked[filepath.Dir(d)] {
			out = append(out, s.env.Pretty(d))
		}
	}
	sort.Strings(out)
	return out
}
