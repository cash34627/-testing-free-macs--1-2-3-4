package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Footprint is how much of the disk one app really takes up.
type Footprint struct {
	Path     string             `json:"path"`
	BundleID string             `json:"bundleId"`
	Version  string             `json:"version"`
	App      int64              `json:"app"`   // the app itself
	Files    int64              `json:"files"` // everything else that is certainly or very likely its own
	Parts    map[Category]int64 `json:"parts"` // both, by kind
	Items    int                `json:"items"` // how many files and folders that is, besides the app
	Unsure   int64              `json:"unsure,omitempty"`
	When     time.Time          `json:"when"`
	Changed  time.Time          `json:"changed"` // the app, when it was scanned
	// Own is what was counted, besides the app, and Maybe what was not.
	Own   []Piece  `json:"own,omitempty"`
	Maybe []string `json:"maybe,omitempty"`
}

// Piece is one file or folder of an app.
type Piece struct {
	Path string   `json:"path"`
	Cat  Category `json:"cat"`
	Size int64    `json:"size"`
}

func (f *Footprint) Total() int64 { return f.App + f.Files }

// Sum turns the scan of an app into its footprint.
func Sum(a *App, r *Report) *Footprint {
	f := &Footprint{Path: a.Path, BundleID: a.BundleID, Version: a.Version, Parts: map[Category]int64{}, When: time.Now(), Changed: changed(a.Path)}
	for _, x := range r.Findings {
		switch {
		case x.Path == a.Path:
			f.App = x.Size
		case x.Confidence == Possible:
			f.Unsure += x.Size
			f.Maybe = append(f.Maybe, x.Path)
			continue
		default:
			f.Files += x.Size
			f.Items++
			f.Own = append(f.Own, Piece{x.Path, x.Category, x.Size})
		}
		f.Parts[x.Category] += x.Size
	}
	return f
}

func changed(p string) time.Time {
	st, err := os.Stat(filepath.Join(p, "Contents"))
	if err != nil {
		if st, err = os.Stat(p); err != nil {
			return time.Time{}
		}
	}
	return st.ModTime()
}

// Fits reports whether a footprint still describes an app.
func (f *Footprint) Fits(a *App) bool {
	return f != nil && f.BundleID == a.BundleID && f.Version == a.Version && f.Changed.Equal(changed(a.Path))
}

// Survey scans many apps, sharing the work they have in common. It reports
// each app as it begins, and as it is done.
func (e *Env) Survey(ctx context.Context, c *Catalog, apps []*App, began func(*App), done func(*App, *Footprint, *Report)) error {
	h := e.newShared()
	const workers = 3
	parallel(len(apps), workers, func(i int) {
		a := apps[i]
		if ctx.Err() != nil {
			return
		}
		began(a)
		if a.Nested { // part of something else, so it has no files of its own
			r := &Report{Findings: []Finding{{Path: a.Path, Category: CatApp, Confidence: Certain, Size: DiskUsage(a.Path)}}}
			done(a, Sum(a, r), nil)
			return
		}
		r, err := e.scan(ctx, c, a, h, nil)
		if err != nil || ctx.Err() != nil {
			return
		}
		done(a, Sum(a, r), r)
	})
	return ctx.Err()
}

// Ledger is the saved result of surveys.
type Ledger struct {
	Format   int                   `json:"format"`
	Access   string                `json:"access"`   // whether macOS let us see everything
	Finished time.Time             `json:"finished"` // when every app had been scanned
	Apps     map[string]*Footprint `json:"apps"`
	Loose    []*Loose              `json:"loose"`

	mu sync.Mutex
}

const ledgerFormat = 3 // 1 left out folders that hold an app of their own, 2 had no loose software

func (e *Env) ledgerFile() string { return filepath.Join(e.supportDir(), "sizes.json") }

// Ledger loads what is known. Anything unreadable just means starting over.
func (e *Env) Ledger() *Ledger {
	l := &Ledger{}
	b, _ := os.ReadFile(e.ledgerFile())
	if json.Unmarshal(b, l) != nil || l.Format != ledgerFormat || l.Apps == nil {
		l = &Ledger{Format: ledgerFormat, Apps: map[string]*Footprint{}}
	}
	for p, f := range l.Apps {
		if f == nil || f.Path != p || f.App < 0 || f.Files < 0 {
			delete(l.Apps, p)
		}
	}
	return l
}

// Began notes what macOS lets the coming survey see, and says whether the
// one before saw less.
func (l *Ledger) Began(access string) (better bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	better = access == "on" && l.Access != "on"
	l.Access = access
	return better
}

// Ended notes that every app has been scanned.
func (l *Ledger) Ended() {
	l.mu.Lock()
	l.Finished = time.Now()
	l.mu.Unlock()
}

// State returns when all apps had been scanned, and whether anything was
// hidden at the time.
func (l *Ledger) State() (finished time.Time, partial bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Finished, l.Access == "off"
}

func (l *Ledger) Put(f *Footprint) {
	l.mu.Lock()
	l.Apps[f.Path] = f
	l.mu.Unlock()
}

func (l *Ledger) Drop(path string) {
	l.mu.Lock()
	delete(l.Apps, path)
	l.mu.Unlock()
}

// SetLoose replaces the list of software without an app.
func (l *Ledger) SetLoose(list []*Loose) {
	l.mu.Lock()
	l.Loose = list
	l.mu.Unlock()
}

// Strays returns the software without an app.
func (l *Ledger) Strays() []*Loose {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*Loose{}, l.Loose...)
}

// Settle takes out what is no longer on the disk.
func (l *Ledger) Settle() {
	l.mu.Lock()
	defer l.mu.Unlock()
	still := func(list []Piece) (out []Piece) {
		for _, x := range list {
			if exists(x.Path) {
				out = append(out, x)
			}
		}
		return out
	}
	for p, f := range l.Apps {
		if own := still(f.Own); len(own) != len(f.Own) {
			now := *f
			now.Own, now.Files, now.Items = own, 0, len(own)
			for _, x := range own {
				now.Files += x.Size
			}
			l.Apps[p] = &now
		}
	}
	var left []*Loose
	for _, x := range l.Loose {
		now := *x
		if now.Parts = still(x.Parts); len(now.Parts) > 0 {
			left = append(left, &now)
		}
	}
	l.Loose = left
}

// Expire makes every app due for another scan, while still showing its size.
func (l *Ledger) Expire() {
	l.mu.Lock()
	for p, f := range l.Apps {
		old := *f // the one in use elsewhere stays as it is
		old.When = time.Time{}
		l.Apps[p] = &old
	}
	l.mu.Unlock()
}

// All copies the footprints.
func (l *Ledger) All() map[string]*Footprint {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]*Footprint, len(l.Apps))
	for p, f := range l.Apps {
		out[p] = f
	}
	return out
}

// Stale lists the apps that still have to be scanned: new ones, changed
// ones, and those last seen longer ago than age.
func (l *Ledger) Stale(apps []*App, age time.Duration) (out []*App) {
	known := l.All()
	for _, a := range apps {
		if f := known[a.Path]; !f.Fits(a) || time.Since(f.When) > age || f.When.After(time.Now().Add(time.Hour)) {
			out = append(out, a)
		}
	}
	return out
}

// Keep forgets apps that are no longer there.
func (l *Ledger) Keep(apps []*App) {
	here := map[string]bool{}
	for _, a := range apps {
		here[a.Path] = true
	}
	l.mu.Lock()
	for p := range l.Apps {
		if !here[p] {
			delete(l.Apps, p)
		}
	}
	l.mu.Unlock()
}

// SaveLedger writes it to disk in one step, so that it is never half there.
func (e *Env) SaveLedger(l *Ledger) error {
	l.mu.Lock() // until the end, as two may want to save at once
	defer l.mu.Unlock()
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.supportDir(), 0o700); err != nil {
		return err
	}
	tmp := e.ledgerFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, e.ledgerFile())
}
