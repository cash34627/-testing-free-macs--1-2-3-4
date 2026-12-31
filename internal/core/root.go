package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// RootPlan is handed to a short-lived copy of this program running as
// administrator. It names original locations only: the helper works out where
// things go and re-checks every item, so the plan cannot be used to move
// files to or from arbitrary places.
type RootPlan struct {
	Op    string     `json:"op"` // remove, erase or retire
	Home  string     `json:"home"`
	UID   int        `json:"uid"`
	IDs   []string   `json:"ids"`
	Items []RootItem `json:"items"`
	Files bool       `json:"files,omitempty"` // the person's own files
	// Own are identifiers that no other app uses. While it is at it, the
	// helper also clears them from the administrator's own Library, which
	// nobody else can look into.
	Own []string `json:"own,omitempty"`
}

// Extra is something the helper found by itself.
type Extra struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Trash string `json:"trash"`
	File  uint64 `json:"file"`
}

type RootItem struct {
	Index    int    `json:"index"`
	Path     string `json:"path"`
	Label    string `json:"label,omitempty"`
	Critical bool   `json:"critical,omitempty"` // stop if this one fails
	Trash    string `json:"trash,omitempty"`    // for erase
	File     uint64 `json:"file,omitempty"`
}

type RootResult struct {
	Errors map[int]string `json:"errors"` // keyed by item index
	Trash  map[int]string `json:"trash"`  // where each item went
	Extra  []Extra        `json:"extra,omitempty"`
}

// ErrCancelled means the person dismissed the password prompt.
var ErrCancelled = errors.New("the administrator password was not entered")

const elevateScript = `on run argv
do shell script (quoted form of item 1 of argv) & " __root " & (quoted form of item 2 of argv) with prompt (item 3 of argv) with administrator privileges
end run`

func (e *Env) elevateWithPassword(p RootPlan) (RootResult, error) {
	var res RootResult
	raw, err := json.Marshal(p)
	if err != nil {
		return res, err
	}
	things := "items"
	if len(p.Items) == 1 {
		things = "item"
	}
	prompt := fmt.Sprintf("%s needs your password to move %d %s installed for all users to the Trash.", AppName, len(p.Items), things)
	switch p.Op {
	case "erase":
		prompt = fmt.Sprintf("%s needs your password to permanently delete %d %s from the Trash.", AppName, len(p.Items), things)
	case "retire":
		prompt = AppName + " needs your password to move files an earlier version kept to the Trash."
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", elevateScript, e.Exe, base64.StdEncoding.EncodeToString(raw), prompt)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "-128") {
			return res, ErrCancelled
		}
		return res, fmt.Errorf("the administrator step failed: %s", strings.TrimSpace(stderr.String()))
	}
	return res, json.Unmarshal(out, &res)
}

// RunRootHelper is the entry point of the elevated process.
func RunRootHelper(arg string) error {
	raw, err := base64.StdEncoding.DecodeString(arg)
	if err != nil {
		return err
	}
	var p RootPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	st, err := os.Stat(p.Home)
	if err != nil {
		return err
	}
	if s, ok := st.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != p.UID || p.UID == 0 {
		return errors.New("home folder does not belong to the user")
	}
	e := NewEnv()
	e.UID = p.UID
	e.Home = filepath.Clean(p.Home)
	res, err := e.ApplyRoot(p)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(res)
}

// ApplyRoot performs a plan with the current process's rights.
func (e *Env) ApplyRoot(p RootPlan) (RootResult, error) {
	res := RootResult{Errors: map[int]string{}, Trash: map[int]string{}}
	switch p.Op {
	case "remove":
		stopped := false
		for _, it := range p.Items {
			to, err := "", errors.New("skipped because the app itself could not be moved")
			if !stopped {
				if err = e.permitted(it.Path, &Profile{IDs: p.IDs}, p.Files); err == nil {
					e.unload(it, "system")
					to, err = e.throw(it.Path)
				}
			}
			if err != nil {
				res.Errors[it.Index] = explain(err)
				stopped = stopped || it.Critical
				continue
			}
			res.Trash[it.Index] = to
		}
		if !stopped {
			res.Extra = e.sweepRoot(p)
		}
	case "erase":
		for _, it := range p.Items {
			if err := e.eraseTrashed(it); err != nil {
				res.Errors[it.Index] = explain(err)
			}
		}
	case "retire": // what an earlier version held in its own folder
		if err := e.emptyVault(e.rootVault()); err != nil {
			res.Errors[0] = explain(err)
		}
		os.Remove(filepath.Dir(e.rootVault()))
	default:
		return res, errors.New("unknown operation")
	}
	return res, nil
}

// throw is discard for the administrator, whose own Trash macOS would use.
func (e *Env) throw(p string) (string, error) {
	if inside(p, e.trash()) {
		return "", e.destroy(p)
	}
	to, err := e.toTrash(p)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		e.unlock(p)
		to, err = e.toTrash(p)
	}
	return to, err
}

// eraseTrashed deletes only what is directly in this person's Trash and is
// still the very file that was put there.
func (e *Env) eraseTrashed(it RootItem) error {
	real, err := filepath.EvalSymlinks(e.trash())
	if err != nil || real != e.trash() || filepath.Clean(it.Trash) != it.Trash || filepath.Dir(it.Trash) != e.trash() {
		return errors.New("it is not in the Trash")
	}
	if it.File == 0 || fileIDOf(it.Trash) != it.File {
		return errors.New("something else has its place in the Trash now")
	}
	return e.destroy(it.Trash)
}

func (e *Env) sweepRoot(p RootPlan) (out []Extra) {
	for _, d := range []string{"Preferences", "Caches", "Application Support", "HTTPStorages", "WebKit", "Saved Application State", "Logs"} {
		dir := e.P("/private/var/root/Library/" + d)
		entries, _ := e.ReadDir(dir)
		for _, en := range entries {
			path, ident := filepath.Join(dir, en.Name()), identity(en.Name())
			if kind, id := bestID(ident, p.Own); kind != exactMatch || strings.Count(id, ".") < 2 || e.Allowed(path, p.Own) != nil {
				continue
			}
			x := Extra{Path: path, Size: DiskUsage(path), File: fileIDOf(path)}
			if x.Trash, _ = e.throw(path); x.Trash != "" && vacant(path) {
				out = append(out, x)
			}
		}
	}
	return out
}

var rename = os.Rename // tests make it fail

// relocate renames without ever overwriting.
func relocate(from, to string) error {
	if _, err := os.Lstat(from); err != nil {
		return err
	}
	if !vacant(to) {
		return fmt.Errorf("something else is already at %s", to)
	}
	err := rename(from, to)
	if st, serr := os.Lstat(from); errors.Is(err, syscall.EACCES) && serr == nil && st.IsDir() && st.Mode().Perm()&0o200 == 0 {
		// Moving a folder needs write permission on it. Some tools make theirs
		// read-only; their owner may still change that.
		if os.Chmod(from, st.Mode().Perm()|0o700) == nil {
			if err = rename(from, to); err == nil {
				os.Chmod(to, st.Mode().Perm())
			} else {
				os.Chmod(from, st.Mode().Perm())
			}
		}
	}
	return err
}

func (e *Env) destroy(p string) error {
	if !exists(p) {
		return nil
	}
	e.Run("/usr/bin/chflags", "-R", "-P", "nouchg", p)
	err := os.RemoveAll(p)
	if err != nil { // read-only folders and rules against deleting come first
		e.Run("/bin/chmod", "-R", "-N", p)
		filepath.WalkDir(p, func(d string, en fs.DirEntry, _ error) error {
			if en != nil && en.IsDir() {
				os.Chmod(d, 0o700) // before its contents are read
			}
			return nil
		})
		err = os.RemoveAll(p)
	}
	return err
}

func (e *Env) isDaemon(p string) bool { return filepath.Dir(p) == e.P("/Library/LaunchDaemons") }

func (e *Env) unload(it RootItem, domain string) {
	if it.Label != "" && (domain != "system" || e.isDaemon(it.Path)) {
		e.Run("/bin/launchctl", "bootout", domain+"/"+it.Label)
	}
}

func explain(err error) string {
	switch {
	case errors.Is(err, syscall.EPERM):
		return "macOS blocked access. Turn on Full Disk Access for " + AppName + " and try again."
	case errors.Is(err, syscall.EACCES):
		return "You don't have permission to move this."
	case errors.Is(err, syscall.EXDEV):
		return "It is on a different disk, so it can't go to this Trash. Remove it in Finder."
	case errors.Is(err, os.ErrNotExist):
		return "It was already gone."
	}
	return err.Error()
}
