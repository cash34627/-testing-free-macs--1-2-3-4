package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

type State string

const (
	Pending  State = "pending"
	Moved    State = "moved"    // to the Trash
	Failed   State = "failed"   // still where it was
	Restored State = "restored" // put back by an earlier version
	Purged   State = "purged"   // permanently deleted
)

type Item struct {
	Path     string   `json:"path"`
	Display  string   `json:"display"`
	Category Category `json:"category"`
	Size     int64    `json:"size"`
	Root     bool     `json:"root"`
	Label    string   `json:"label,omitempty"`
	State    State    `json:"state"`
	Error    string   `json:"error,omitempty"`
	// Late means it was found by a later check rather than the first scan.
	Late bool `json:"late,omitempty"`
	// Trash is where it is now, and File the number that proves it.
	Trash string `json:"trash,omitempty"`
	File  uint64 `json:"file,omitempty"`
}

// Record is the account of one removal. It is written before the first file
// moves, and lets the Mac be searched for the app again later.
type Record struct {
	ID       string    `json:"id"`
	When     time.Time `json:"when"`
	Name     string    `json:"name"`
	BundleID string    `json:"bundleId"`
	Version  string    `json:"version"`
	Items    []Item    `json:"items"`
	Profile  *Profile  `json:"profile,omitempty"`
	// Skipped lists files the person saw and chose to keep.
	Skipped []string `json:"skipped,omitempty"`
	// Passwords counts keychain entries that were deleted.
	Passwords int `json:"passwords,omitempty"`
	// Files marks a removal of the person's own files rather than an app.
	Files bool `json:"files,omitempty"`
	// Thrown identifies an app that was already in the Trash.
	Thrown uint64 `json:"thrown,omitempty"`
}

type Request struct {
	Name     string
	Profile  *Profile // nil when clearing leftovers of an unknown app
	Findings []Finding
	Skipped  []string // files that were shown but not chosen
	Secrets  []Secret // passwords to delete, which do not go to the Trash
	Force    bool     // end the app even if it refuses to quit
	// Files allows the person's own files, chosen on the storage map.
	Files bool
	// say reports progress, if anyone is interested.
	say func(part float64, text string)
}

// ErrStillRunning asks the caller to confirm before forcing an app to quit.
var ErrStillRunning = errors.New("still open")

// ErrUntouched wraps failures that left everything as it was.
type ErrUntouched struct{ Reason string }

func (e ErrUntouched) Error() string { return e.Reason }

func (r *Record) ids() []string {
	if r.Profile == nil {
		return nil
	}
	return r.Profile.IDs
}

func newRecordID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func (e *Env) Remove(req Request) (*Record, error) {
	if len(req.Findings) == 0 {
		return nil, ErrUntouched{"Nothing was selected."}
	}
	for _, f := range req.Findings {
		if err := e.permitted(f.Path, req.Profile, req.Files); err != nil {
			return nil, ErrUntouched{fmt.Sprintf("Nothing was removed: %s can't be touched (%s).", e.Pretty(f.Path), err)}
		}
	}
	if err := e.stop(req); err != nil {
		return nil, err
	}

	r := &Record{ID: newRecordID(), When: time.Now(), Name: req.Name, Profile: req.Profile, Skipped: req.Skipped, Files: req.Files}
	if req.Profile != nil {
		r.Version, r.BundleID = req.Profile.Version, req.Profile.BundleID
		if inside(req.Profile.Path, e.trash()) {
			r.Thrown = fileIDOf(req.Profile.Path)
		}
	}
	for _, f := range req.Findings {
		r.Items = append(r.Items, e.item(f))
	}
	sort.SliceStable(r.Items, func(i, j int) bool { return r.Items[i].Category == CatApp && r.Items[j].Category != CatApp })
	if err := e.save(r); err != nil {
		return nil, ErrUntouched{"Nothing was removed: the list of files could not be written (" + err.Error() + ")."}
	}
	untouched := func(why string) (*Record, error) {
		e.forget(r)
		return nil, ErrUntouched{"Nothing was removed: " + why}
	}

	// The app decides. If it cannot be moved, nothing else is touched: an app
	// stripped of its settings is worse than one left alone. So first see
	// whether it can, then ask for the password, and only then begin.
	app := &r.Items[0]
	isApp := app.Category == CatApp
	if isApp && !app.Root {
		if err := e.movable(app.Path); err != nil {
			return untouched("the app could not be moved. " + explain(err))
		}
	}
	if err := e.rootStep(r); err != nil {
		if !r.begun() {
			return untouched(err.Error() + ".")
		}
		e.save(r)
		return r, fmt.Errorf("stopped part-way: %w. What was removed is in the Trash", err)
	}
	if isApp && app.Root && app.State == Failed {
		if e.askFinder(&Record{Items: r.Items[:1]}); app.State == Failed {
			return untouched("the app could not be moved. " + app.Error)
		}
		for i := range r.Items { // the helper left these because of the app
			if it := &r.Items[i]; it.Root && it.State == Failed {
				it.State, it.Error = Pending, ""
			}
		}
		e.rootStep(r)
	}
	if isApp && !e.sameAppElsewhere(req.Profile) {
		// Its camera, microphone and other permissions.
		e.Run("/usr/bin/tccutil", "reset", "All", req.Profile.BundleID)
	}
	e.moveRest(r, req.say)
	e.save(r)
	e.settle(req, r)
	return r, e.save(r)
}

func (e *Env) item(f Finding) Item {
	return Item{Path: f.Path, Display: e.Pretty(f.Path), Category: f.Category, Size: f.Size,
		Root: e.needsAdmin(f.Path), Label: f.label, State: Pending, File: fileIDOf(f.Path)}
}

// begun reports whether anything has left its place.
func (r *Record) begun() bool {
	for _, it := range r.Items {
		if it.State == Moved || it.State == Purged {
			return true
		}
	}
	return false
}

const asideExt = ".extirpate"

// Rescue gives apps their name back that were being tried for moving when
// the power went out.
func (e *Env) Rescue() {
	for _, d := range e.appDirs() {
		entries, _ := e.ReadDir(d)
		for _, en := range entries {
			if n := en.Name(); strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".app"+asideExt) {
				relocate(filepath.Join(d, n), filepath.Join(d, strings.TrimSuffix(n[1:], asideExt)))
			}
		}
	}
}

// movable tries whether macOS lets us move an app, by renaming it and back.
func (e *Env) movable(p string) error {
	aside := filepath.Join(filepath.Dir(p), "."+filepath.Base(p)+asideExt)
	try := func() error {
		if err := relocate(p, aside); err != nil {
			return err
		}
		// Whatever happens, the app must not stay under the other name.
		err := relocate(aside, p)
		for n := 0; err != nil && n < 5; n++ {
			time.Sleep(settleTime / 10)
			e.unlock(aside)
			err = relocate(aside, p)
		}
		return err
	}
	err := try()
	if err != nil && exists(p) {
		e.unlock(p)
		err = try()
	}
	return err
}

// unlock lifts what most often keeps a file in place: being locked in
// Finder, or a rule against deleting it.
func (e *Env) unlock(p string) {
	e.Run("/usr/bin/chflags", "-h", "nouchg", p)
	e.Run("/bin/chmod", "-h", "-N", p)
}

func (e *Env) sameAppElsewhere(p *Profile) bool {
	if p == nil || p.BundleID == "" {
		return true // not known, so leave permissions alone
	}
	for _, a := range e.Apps() {
		if a.Path != p.Path && strings.EqualFold(a.BundleID, p.BundleID) {
			return true
		}
	}
	return false
}

// moveRest moves everything that is still waiting. What refuses gets a second
// try as administrator, and a last one by Finder.
func (e *Env) moveRest(r *Record, say func(float64, string)) {
	var wait []int
	for i, it := range r.Items {
		if !it.Root && it.State == Pending {
			wait = append(wait, i)
		}
	}
	// Caches and logs go last and fast: nobody wants to put those back.
	worth := func(i int) bool { c := r.Items[i].Category; return !r.Files && c != CatCache && c != CatLogs }
	sort.SliceStable(wait, func(a, b int) bool { return worth(wait[a]) && !worth(wait[b]) })
	stubborn := false
	for n, i := range wait {
		it := &r.Items[i]
		if say != nil {
			say(float64(n)/float64(len(wait)), fmt.Sprintf("Moving to the Trash: %d of %d", n+1, len(wait)))
		}
		if e.moveOut(it); it.State == Failed && exists(it.Path) {
			it.Root, it.State, stubborn = true, Pending, true
		}
		if e.Trash != nil && it.State == Moved && worth(i) && n < len(wait)-1 {
			time.Sleep(trashPause)
		}
	}
	if stubborn {
		if err := e.rootStep(r); err != nil {
			for i := range r.Items {
				if it := &r.Items[i]; it.Root && it.State == Pending {
					it.Root, it.State = false, Failed
				}
			}
			if errors.Is(err, ErrCancelled) {
				return
			}
		}
	}
	e.askFinder(r)
}

// permitted is the check every path passes before it is touched. A folder
// among the person's own files must also carry the app's own name.
func (e *Env) permitted(p string, app *Profile, files bool) error {
	if files {
		return e.Removable(p)
	}
	var ids []string
	if app != nil {
		ids = app.IDs
	}
	err := e.Allowed(p, ids)
	if err != nil && app != nil && e.isPersonal(p) && isDir(p) && (app.named(filepath.Base(p)) || filepath.Dir(p) == e.Home && app.begins(filepath.Base(p))) {
		return nil
	}
	return err
}

// places are where a removed app's programs were, and where they are now.
func (e *Env) places(r *Record) (out []string) {
	for _, it := range r.Items {
		if it.Category != CatOther {
			out = append(out, it.Path)
		}
		if it.Trash != "" {
			out = append(out, it.Trash)
		}
	}
	return out
}

// stop quits the app, and helpers running from anything about to be removed.
func (e *Env) stop(req Request) error {
	app, places := "", []string{}
	if req.Profile != nil && req.Profile.Path != "" {
		app = req.Profile.Path
		places = append(places, app)
	}
	for _, f := range req.Findings {
		if f.Category != CatOther { // a second copy may be in use on purpose
			places = append(places, f.Path)
		}
	}
	if len(processesIn(places, e.processes())) == 0 {
		return nil
	}
	main := func(ps []process) (out []process) {
		for _, p := range ps {
			if app != "" && (inside(p.path, filepath.Join(app, "Contents", "MacOS")) || inside(p.path, filepath.Join(app, "Wrapper"))) {
				out = append(out, p)
			}
		}
		return out
	}
	for _, p := range main(processesIn(places, e.processes())) {
		if !e.Quit(p.pid) {
			e.Kill(p.pid, syscall.SIGTERM)
		}
	}
	wait := func(limit time.Duration, pick func([]process) []process) []process {
		for end := time.Now().Add(limit); ; time.Sleep(200 * time.Millisecond) {
			left := pick(processesIn(places, e.processes()))
			if len(left) == 0 || time.Now().After(end) {
				return left
			}
		}
	}
	all := func(ps []process) []process { return ps }
	patience := quitPatience
	if req.Force {
		patience /= 4 // it already had its full chance
	}
	if left := wait(patience, main); len(left) > 0 {
		if !req.Force {
			return ErrStillRunning
		}
		for _, p := range left {
			e.Kill(p.pid, syscall.SIGKILL)
		}
	}
	for _, p := range wait(quitPatience/8, all) {
		e.Kill(p.pid, syscall.SIGTERM)
	}
	for _, p := range wait(quitPatience/4, all) {
		e.Kill(p.pid, syscall.SIGKILL)
	}
	return nil
}

var quitPatience = 8 * time.Second

func (e *Env) userDomain() string { return fmt.Sprintf("gui/%d", e.UID) }

func (e *Env) moveOut(it *Item) {
	e.unload(RootItem{Path: it.Path, Label: it.Label}, e.userDomain())
	to, err := e.discard(it.Path)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		e.unlock(it.Path)
		to, err = e.discard(it.Path)
	}
	if err != nil {
		it.State, it.Error = Failed, explain(err)
		return
	}
	it.went(to)
}

func (it *Item) went(to string) {
	it.State, it.Error, it.Trash = Moved, "", to
	if to == "" {
		it.State = Purged
	}
}

// rootStep performs the administrator's share in one prompt.
func (e *Env) rootStep(r *Record) error {
	p := RootPlan{Op: "remove", Home: e.Home, UID: e.UID, IDs: r.ids(), Files: r.Files}
	if r.Profile != nil {
		p.Own = r.Profile.Own
	}
	for i, it := range r.Items {
		if it.Root && it.State == Pending {
			p.Items = append(p.Items, RootItem{Index: i, Path: it.Path, Label: it.Label, Critical: it.Category == CatApp})
		}
	}
	if len(p.Items) == 0 {
		return nil
	}
	res, err := e.Elevate(p)
	if err != nil {
		if !errors.Is(err, ErrCancelled) {
			// The helper may have died part-way; trust the disk, not the reply.
			for _, ri := range p.Items {
				if it := &r.Items[ri.Index]; vacant(it.Path) {
					it.went(e.inTrash(it.File))
					it.State = Moved
				}
			}
		}
		return err
	}
	for _, ri := range p.Items {
		it := &r.Items[ri.Index]
		if msg, bad := res.Errors[ri.Index]; bad {
			it.State, it.Error = Failed, msg
			continue
		}
		it.went(res.Trash[ri.Index])
		if !e.isDaemon(it.Path) { // those the helper has stopped
			e.unload(RootItem{Path: it.Path, Label: it.Label}, e.userDomain())
		}
	}
	for _, x := range res.Extra { // found where only the administrator can look
		r.Items = append(r.Items, Item{Path: x.Path, Display: e.Pretty(x.Path), Category: CatOther, Size: x.Size, Root: true, Late: true,
			State: Moved, Trash: x.Trash, File: x.File})
	}
	return nil
}

// settle tells macOS what changed.
func (e *Env) settle(req Request, r *Record) {
	e.endJobs(req.Profile)
	// The preferences daemon would otherwise write its cached copy back.
	e.Run("/usr/bin/killall", "cfprefsd")
	if r.Items[0].Category == CatApp && r.Items[0].State == Moved {
		e.Run(lsregister, "-u", r.Items[0].Path)
		e.takeFromDock(r.Items[0].Path)
	}
	for _, sec := range req.Secrets {
		if _, err := e.Run("/usr/bin/security", "delete-generic-password", "-s", sec.Service, "-a", sec.Account); err == nil {
			r.Passwords++
		}
	}
	time.Sleep(settleTime)
}

const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

var settleTime = 1200 * time.Millisecond

func (e *Env) recordDir() string { return e.Lib("Application Support", AppName, "History") }

func (e *Env) save(r *Record) error {
	if err := os.MkdirAll(e.recordDir(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(e.recordDir(), r.ID+".json")
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (e *Env) forget(r *Record) {
	os.Remove(filepath.Join(e.recordDir(), r.ID+".json"))
}

var recordID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)

// Record loads one removal, reconciling it with the disk in case it was
// interrupted.
func (e *Env) Record(id string) (*Record, error) {
	if !recordID.MatchString(id) {
		return nil, errors.New("no such removal")
	}
	data, err := os.ReadFile(filepath.Join(e.recordDir(), id+".json"))
	if err != nil {
		return nil, errors.New("no such removal")
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	for i := range r.Items {
		if it := &r.Items[i]; it.State == Pending {
			if it.State = Failed; vacant(it.Path) {
				it.State, it.Trash = Moved, e.inTrash(it.File)
			}
		}
	}
	return &r, nil
}

// History lists removals, newest first.
func (e *Env) History() []*Record {
	out := []*Record{}
	entries, _ := os.ReadDir(e.recordDir())
	for _, en := range entries {
		if id, ok := strings.CutSuffix(en.Name(), ".json"); ok {
			if r, err := e.Record(id); err == nil {
				out = append(out, r)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

// Prune forgets old removals of the person's own files. Those of apps stay,
// because they are needed for looking again.
func (e *Env) Prune() {
	for _, r := range e.History() {
		if r.Files && time.Since(r.When) > 24*time.Hour {
			e.forget(r)
		}
	}
}

// Removed lists the apps that were removed and are still gone, newest first
// and each once, for looking again.
func (e *Env) Removed(c *Catalog) []*Record {
	out, seen := []*Record{}, map[string]bool{}
	for _, r := range e.History() {
		if r.Files || r.Profile == nil || seen[r.Name] || !r.begun() || (c != nil && c.Installed(r.BundleID) != nil) {
			continue
		}
		seen[r.Name] = true
		out = append(out, r)
	}
	return out
}
