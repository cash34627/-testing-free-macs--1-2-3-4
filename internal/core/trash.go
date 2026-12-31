package core

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Everything Extirpate removes goes to the Trash, where macOS keeps things
// until they are put back or the Trash is emptied.

func (e *Env) trash() string { return filepath.Join(e.Home, ".Trash") }

// trashPause separates calls to macOS. Finder only remembers where a file
// came from, for Put Back, if the previous one was a moment ago.
var trashPause = 2100 * time.Millisecond

// vacant is stricter than !exists: macOS may refuse to say.
func vacant(p string) bool {
	_, err := os.Lstat(p)
	return errors.Is(err, fs.ErrNotExist)
}

// nameInTrash finds a free name there, the way Finder does: "Notes 2.app".
func (e *Env) nameInTrash(from string) string {
	base := filepath.Base(from)
	ext := filepath.Ext(base)
	if ext == base || len(ext) > 20 {
		ext = ""
	}
	stem := strings.TrimSuffix(base, ext)
	name := func(suffix string) string {
		s := stem
		for len(s)+len(suffix)+len(ext) > 255 { // the longest name a disk allows
			_, n := utf8.DecodeLastRuneInString(s)
			s = s[:len(s)-n]
		}
		return filepath.Join(e.trash(), s+suffix+ext)
	}
	if p := name(""); vacant(p) {
		return p
	}
	for i := 2; i < 1000; i++ {
		if p := name(fmt.Sprintf(" %d", i)); vacant(p) {
			return p
		}
	}
	return name(" " + newRecordID())
}

// toTrash moves something to the Trash by renaming it.
func (e *Env) toTrash(from string) (string, error) {
	dir := e.trash()
	st, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", err
		}
		if os.Geteuid() == 0 {
			os.Lchown(dir, e.UID, -1)
		}
	} else if err == nil && !st.IsDir() {
		return "", errors.New("your Trash is not an ordinary folder")
	}
	to := e.nameInTrash(from)
	return to, relocate(from, to)
}

// discard puts something in the Trash and says where it went. What already
// was in the Trash is deleted instead, and has no place to go.
func (e *Env) discard(p string) (string, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if inside(p, e.trash()) {
		return "", e.destroy(p)
	}
	// macOS follows links when given a folder, so those are only renamed.
	if e.Trash != nil && st.Mode()&os.ModeSymlink == 0 {
		if to, _ := e.Trash(p); vacant(p) {
			if to == "" {
				to = e.inTrash(fileID(st))
			}
			return to, nil
		}
	}
	return e.toTrash(p)
}

// fileID is the number the disk knows a file by. Moving does not change it.
func fileID(st os.FileInfo) uint64 {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return uint64(s.Ino)
	}
	return 0
}

func fileIDOf(p string) uint64 {
	st, err := os.Lstat(p)
	if err != nil {
		return 0
	}
	return fileID(st)
}

// inTrash finds a file in the Trash by its number.
func (e *Env) inTrash(id uint64) string {
	entries, _ := e.ReadDir(e.trash())
	for _, en := range entries {
		if p := filepath.Join(e.trash(), en.Name()); id != 0 && fileIDOf(p) == id {
			return p
		}
	}
	return ""
}

// held reports whether an item is still in the Trash, and is the same one.
func (it *Item) held() bool {
	return it.State == Moved && it.Trash != "" && it.File != 0 && fileIDOf(it.Trash) == it.File
}

// Held is how much of a removal is still in the Trash.
func (r *Record) Held() (n int64) {
	for i := range r.Items {
		if r.Items[i].held() {
			n += r.Items[i].Size
		}
	}
	return n
}

// Erase permanently deletes from the Trash what one removal put there.
func (e *Env) Erase(id string) (*Record, error) {
	r, err := e.Record(id)
	if err != nil {
		return nil, err
	}
	plan := RootPlan{Op: "erase", Home: e.Home, UID: e.UID}
	for i := range r.Items {
		it := &r.Items[i]
		if !it.held() {
			continue
		}
		if filepath.Dir(it.Trash) != e.trash() {
			it.Error = "It is in the Trash of another disk. Empty the Trash in Finder to delete it."
			continue
		}
		if err := e.destroy(it.Trash); err != nil {
			it.Error = explain(err)
			plan.Items = append(plan.Items, RootItem{Index: i, Trash: it.Trash, File: it.File})
			continue
		}
		it.State, it.Error = Purged, ""
	}
	if len(plan.Items) > 0 {
		var res RootResult
		if res, err = e.Elevate(plan); err == nil {
			for _, ri := range plan.Items {
				it := &r.Items[ri.Index]
				if it.Error = res.Errors[ri.Index]; it.Error == "" {
					it.State = Purged
				}
			}
		}
	}
	if serr := e.save(r); err == nil {
		err = serr
	}
	return r, err
}

const finderScript = `on run argv
tell application "Finder"
repeat with p in argv
try
delete (POSIX file p as alias)
end try
end repeat
end tell
end run`

// askFinder is the last resort for what neither we nor the administrator
// could move. Finder has rights of its own, and may ask for a password.
func (e *Env) askFinder(r *Record) {
	args := []string{"-e", finderScript}
	for _, it := range r.Items {
		if st, err := os.Lstat(it.Path); err == nil && it.State == Failed && st.Mode()&os.ModeSymlink == 0 {
			args = append(args, it.Path)
		}
	}
	if len(args) == 2 {
		return
	}
	e.Run("/usr/bin/osascript", args...)
	for i := range r.Items {
		if it := &r.Items[i]; it.State == Failed && vacant(it.Path) {
			it.State, it.Error, it.Trash = Moved, "", e.inTrash(it.File)
		}
	}
}

// Trashed lists apps that were thrown away in Finder, which leaves all their
// other files behind.
func (e *Env) Trashed(c *Catalog) []*App {
	out := []*App{}
	if c == nil {
		return out
	}
	entries, _ := e.ReadDir(e.trash())
	var past []*Record
	for _, en := range entries {
		if !strings.HasSuffix(strings.ToLower(en.Name()), ".app") {
			continue
		}
		p := filepath.Join(e.trash(), en.Name())
		a := LoadApp(p)
		if a == nil || a.BundleID == "" || a.BundleID == BundleID || a.Apple || c.Installed(a.BundleID) != nil {
			continue
		}
		if past == nil {
			past = e.History()
		}
		if !dealtWith(past, p) {
			a.Trashed = true
			out = append(out, a)
		}
	}
	return out
}

// dealtWith reports whether Extirpate already cleared up after an app that
// is in the Trash, or put it there itself.
func dealtWith(past []*Record, p string) bool {
	id := fileIDOf(p)
	for _, r := range past {
		if r.Profile != nil && r.Profile.Path == p && r.Thrown == id {
			return true
		}
		for _, it := range r.Items {
			if it.Trash == p && it.File == id {
				return true
			}
		}
	}
	return false
}

// ---- what version 3 and earlier kept for undo ----

func (e *Env) rootVault() string {
	return e.P("/Library/Application Support/" + AppName + "/Vault.noindex")
}

func (e *Env) userVault() string { return e.Lib("Application Support", AppName, "Vault.noindex") }

// OldVault is the size of what an earlier version still holds.
func (e *Env) OldVault() (n int64) {
	for _, v := range []string{e.userVault(), e.rootVault()} {
		if len(vaulted(v)) > 0 {
			n += DiskUsage(v)
		}
	}
	return n
}

// vaulted lists the files in a vault, which are at vault/removal/number/name.
func vaulted(vault string) (out []string) {
	records, _ := os.ReadDir(vault)
	for _, r := range records {
		slots, _ := os.ReadDir(filepath.Join(vault, r.Name()))
		for _, s := range slots {
			files, _ := os.ReadDir(filepath.Join(vault, r.Name(), s.Name()))
			for _, f := range files {
				out = append(out, filepath.Join(vault, r.Name(), s.Name(), f.Name()))
			}
		}
	}
	return out
}

// emptyVault moves a vault's files to the Trash and removes its folders.
func (e *Env) emptyVault(vault string) error {
	var failed error
	for _, p := range vaulted(vault) {
		if _, err := e.toTrash(p); err != nil {
			failed = err
		}
	}
	records, _ := os.ReadDir(vault)
	for _, r := range records {
		slots, _ := os.ReadDir(filepath.Join(vault, r.Name()))
		for _, s := range slots {
			os.Remove(filepath.Join(vault, r.Name(), s.Name())) // only if empty
		}
		os.Remove(filepath.Join(vault, r.Name()))
	}
	os.Remove(vault)
	return failed
}

// RetireVault moves what an earlier version held to the Trash.
func (e *Env) RetireVault() error {
	if err := e.emptyVault(e.userVault()); err != nil {
		return errors.New(explain(err))
	}
	if !exists(filepath.Dir(e.rootVault())) {
		return nil
	}
	res, err := e.Elevate(RootPlan{Op: "retire", Home: e.Home, UID: e.UID, Items: []RootItem{{}}})
	if msg := res.Errors[0]; err == nil && msg != "" {
		return errors.New(msg)
	}
	return err
}
