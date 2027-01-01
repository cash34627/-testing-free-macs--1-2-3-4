// Package server exposes the engine to the app's own window over a loopback
// connection. Every request must carry a secret generated at launch, and the
// window can only act on files the engine itself reported.
package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"extirpate/internal/core"
)

//go:embed web
var web embed.FS

type Server struct {
	vol     core.Volume // under mu
	volTime time.Time

	env   *core.Env
	token string
	host  string

	patience time.Duration // between signs of life during long work

	job      sync.Mutex // held while files are being moved
	busy     atomic.Bool
	lastSeen atomic.Int64
	ready    sync.Once
	// OnReady runs when the interface has loaded and made its first request.
	OnReady func()
	// Quit ends the app.
	Quit func()

	mu       sync.Mutex
	catalog  *core.Catalog
	scans    map[string]*scan
	progress core.Progress
	round    int
	opened   string // an app dropped onto the Dock icon
	trashed  []*core.App
	disk     *core.DiskMap
	moves    int // removals so far
	ledger   *core.Ledger
	reports  map[string]*core.Report // from the survey, by app
	run      *run                    // the survey at work, or the last one
}

// scan is what the engine offered. Only files listed in one can be removed.
type scan struct {
	name     string
	profile  *core.Profile
	findings []core.Finding
	secrets  []core.Secret
	files    bool // the person's own files, not an app's
}

func New(env *core.Env) *Server {
	b := make([]byte, 32)
	rand.Read(b)
	s := &Server{env: env, token: hex.EncodeToString(b), scans: map[string]*scan{}, reports: map[string]*core.Report{}, ledger: env.Ledger(), patience: 5 * time.Second, Quit: func() {}}
	s.lastSeen.Store(time.Now().Unix())
	return s
}

// Opened remembers an app to show as soon as the page asks.
func (s *Server) Opened(path string) {
	s.mu.Lock()
	s.opened = path
	s.mu.Unlock()
}

// Start listens on a free loopback port and returns the address to open.
func (s *Server) Start() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s.host = l.Addr().String()
	go http.Serve(l, s.handler())
	s.env.Rescue()
	go s.env.Prune()
	return "http://" + s.host + "/#" + s.token, nil
}

// Busy reports whether files are being moved right now.
func (s *Server) Busy() bool { return s.busy.Load() }

// Idle returns how long ago the interface last made contact.
func (s *Server) Idle() time.Duration { return time.Since(time.Unix(s.lastSeen.Load(), 0)) }

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))

	api := func(pattern string, fn func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !s.authorised(r.Header.Get("X-Token")) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			s.lastSeen.Store(time.Now().Unix())
			s.ready.Do(func() {
				if s.OnReady != nil {
					s.OnReady()
				}
			})
			type answer struct {
				v   any
				err error
			}
			done := make(chan answer, 1)
			go func() {
				defer func() {
					if p := recover(); p != nil {
						done <- answer{nil, fmt.Errorf("something went wrong inside Extirpate: %v", p)}
					}
				}()
				v, err := fn(r)
				done <- answer{v, err}
			}()
			w.Header().Set("Content-Type", "application/json")
			// WebKit gives up on an answer after a minute of silence, and a
			// thorough scan or a password prompt can take longer. Spaces before
			// JSON mean nothing, so they keep the connection alive.
			var a answer
			for waiting, begun := true, false; waiting; {
				select {
				case a = <-done:
					waiting = false
					if a.err != nil && !begun {
						w.WriteHeader(http.StatusConflict)
					}
				case <-time.After(s.patience):
					begun = true
					w.Write([]byte(" "))
					http.NewResponseController(w).Flush()
				}
			}
			s.lastSeen.Store(time.Now().Unix())
			if a.err != nil {
				var whole core.ErrUntouched
				a.v = map[string]any{"failed": true, "error": a.err.Error(), "running": errors.Is(a.err, core.ErrStillRunning), "untouched": errors.As(a.err, &whole)}
			}
			json.NewEncoder(w).Encode(a.v)
		})
	}
	api("GET /api/status", s.status)
	api("GET /api/apps", s.apps)
	api("GET /api/progress", func(*http.Request) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.progress, nil
	})
	api("GET /api/self", func(*http.Request) (any, error) { return s.env.SelfParts(), nil })
	api("GET /api/removed", s.removed)
	api("GET /api/survey", func(*http.Request) (any, error) { return s.surveyState(), nil })
	api("POST /api/survey", s.startSurvey)
	api("POST /api/survey/stop", func(*http.Request) (any, error) { s.stopSurvey(); return true, nil })
	api("POST /api/scan", s.scanApp)
	api("POST /api/recheck", s.recheck)
	api("POST /api/search", s.search)
	api("POST /api/remove", s.remove)
	api("POST /api/more", s.more)
	api("GET /api/disk", s.diskNow)
	api("POST /api/disk/measure", s.measure)
	api("POST /api/disk/look", s.look)
	api("GET /api/disk/cleanup", s.cleanup)
	api("POST /api/disk/pick", s.pickFile)
	api("POST /api/access/repair", func(*http.Request) (any, error) {
		if err := s.env.RepairAccess(); err != nil {
			return nil, errors.New("macOS would not reset the switch. Remove Extirpate from the list with the minus button, then add it again")
		}
		return true, s.openAccess()
	})
	api("POST /api/access/check", func(*http.Request) (any, error) {
		return map[string]string{"now": s.env.Access(), "fresh": s.env.AccessFor()}, nil
	})
	api("POST /api/reopen", func(*http.Request) (any, error) {
		if err := s.env.Reopen(); err != nil {
			return nil, err
		}
		s.leave()
		return true, nil
	})
	api("POST /api/erase", s.erase)
	api("POST /api/vault", func(*http.Request) (any, error) {
		_, err := s.exclusively(func() (*core.Record, error) { return nil, s.env.RetireVault() })
		return true, err
	})
	api("POST /api/trash", func(*http.Request) (any, error) {
		_, err := s.env.Run("/usr/bin/open", s.env.Home+"/.Trash")
		return true, err
	})
	api("POST /api/reveal", s.reveal)
	api("POST /api/settings", func(*http.Request) (any, error) {
		return true, s.openAccess()
	})
	api("POST /api/settle", func(*http.Request) (any, error) {
		if err := s.env.Settle(); err != nil {
			return nil, err
		}
		s.leave()
		return true, nil
	})
	api("POST /api/self/uninstall", s.uninstallSelf)
	api("POST /api/self/retry", func(*http.Request) (any, error) { return core.SelfResult{Stuck: s.env.RemoveOwnApps()}, nil })
	api("POST /api/quit", func(*http.Request) (any, error) { s.leave(); return true, nil })
	mux.HandleFunc("GET /api/icon", s.icon)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Refuse requests that reached us through another name (DNS rebinding).
		if r.Host != s.host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) authorised(t string) bool {
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.token)) == 1
}

func body[T any](r *http.Request) (T, error) {
	var v T
	err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8<<20)).Decode(&v)
	return v, err
}

type pathRequest struct {
	Path string `json:"path"`
}

// leave quits once the answer to the current request is on its way.
func (s *Server) leave() { time.AfterFunc(300*time.Millisecond, s.Quit) }

func (s *Server) status(*http.Request) (any, error) {
	s.mu.Lock()
	open := s.opened
	s.opened = ""
	s.mu.Unlock()
	trashed := s.env.Trashed(s.current())
	s.mu.Lock()
	s.trashed = trashed
	s.mu.Unlock()
	return map[string]any{"access": s.env.Access(), "settled": s.env.Settled(), "open": open, "version": core.Version,
		"trashed": trashed, "vault": s.env.OldVault(), "mac": s.env.Mac()}, nil
}

func (s *Server) openAccess() error {
	_, err := s.env.Run("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles")
	return err
}

func (s *Server) uninstallSelf(*http.Request) (any, error) {
	if !s.job.TryLock() {
		return nil, errors.New("another removal is still running")
	}
	s.busy.Store(true)
	defer func() { s.busy.Store(false); s.job.Unlock() }()
	return s.env.SelfUninstall()
}

// apps lists all software: the apps, and what runs without one.
func (s *Server) apps(*http.Request) (any, error) {
	list := s.load().All()
	for _, l := range s.ledger.Strays() {
		list = append(list, l.App())
	}
	return list, nil
}

func (s *Server) loose(path string) *core.Loose {
	for _, l := range s.ledger.Strays() {
		if l.Path() == path {
			return l
		}
	}
	return nil
}

// load lists the apps on this Mac afresh.
func (s *Server) load() *core.Catalog {
	c := s.env.Catalog()
	c.System = s.env.SystemApps()
	s.mu.Lock()
	s.catalog = c
	s.mu.Unlock()
	return c
}

func (s *Server) current() *core.Catalog {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.catalog
}

func (s *Server) find(path string) (*core.Catalog, *core.App, error) {
	if c := s.current(); c != nil {
		s.mu.Lock()
		thrown := s.trashed
		s.mu.Unlock()
		for _, a := range append(append([]*core.App{}, c.Apps...), thrown...) {
			if a.Path == path {
				return c, a, nil
			}
		}
	}
	return nil, nil, errors.New("that app is no longer installed")
}

// begin returns the function a new scan reports to. Reports of an earlier
// scan that is still winding down are ignored from here on.
func (s *Server) begin() func(core.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.round++
	round := s.round
	s.progress = core.Progress{}
	return func(p core.Progress) {
		s.mu.Lock()
		if s.round == round {
			s.progress = p
		}
		s.mu.Unlock()
	}
}

// offer remembers a scan under a key and sends it to the page.
func (s *Server) offer(key, name string, r *core.Report, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.scans[key] = &scan{name: name, profile: r.Profile, findings: r.Findings, secrets: r.Secrets}
	s.mu.Unlock()
	return struct {
		Key  string `json:"key"`
		Busy string `json:"busy,omitempty"`
		*core.Report
	}{key, s.env.Busy(r), r}, nil
}

func (s *Server) scanApp(r *http.Request) (any, error) {
	req, err := body[struct {
		Path  string `json:"path"`
		Fresh bool   `json:"fresh"` // even if the survey was here just now
	}](r)
	if err != nil {
		return nil, err
	}
	if l := s.loose(req.Path); l != nil {
		rep, err := s.env.ScanLoose(r.Context(), s.env.Catalog(), l, s.begin())
		return s.offer(req.Path, l.Name, rep, err)
	}
	c, a, err := s.find(req.Path)
	if err != nil {
		return nil, err
	}
	if rep := s.recent(a); rep != nil && !req.Fresh {
		return s.offer("app:"+a.Path, a.Name, rep, nil)
	}
	rep, err := s.env.Scan(r.Context(), c, a, s.begin())
	if err == nil && !a.Trashed {
		s.learned(a, core.Sum(a, rep), rep)
	}
	return s.offer("app:"+a.Path, a.Name, rep, err)
}

type idRequest struct {
	ID string `json:"id"`
}

func (s *Server) recheck(r *http.Request) (any, error) {
	req, err := body[idRequest](r)
	if err != nil {
		return nil, err
	}
	rep, err := s.env.Recheck(r.Context(), req.ID, s.begin())
	name := ""
	if err == nil {
		name = rep.Profile.Name
	}
	return s.offer("again:"+req.ID, name, rep, err)
}

func (s *Server) search(r *http.Request) (any, error) {
	req, err := body[struct{ Query string }](r)
	if err != nil {
		return nil, err
	}
	rep, err := s.env.Search(r.Context(), req.Query, s.begin())
	name := ""
	if err == nil {
		name = rep.Profile.Name
	}
	return s.offer("name:"+req.Query, name, rep, err)
}

type removeRequest struct {
	Key       string   `json:"key"`
	Paths     []string `json:"paths"`
	Force     bool     `json:"force"`
	Passwords bool     `json:"passwords"`
}

func (s *Server) remove(r *http.Request) (any, error) {
	in, err := body[removeRequest](r)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	offered := s.scans[in.Key]
	s.mu.Unlock()
	if offered == nil {
		return nil, errors.New("scan the app again first")
	}
	req := core.Request{Name: offered.name, Profile: offered.profile, Force: in.Force, Files: offered.files}
	if in.Passwords {
		req.Secrets = offered.secrets
	}
	chosen := map[string]bool{}
	for _, p := range in.Paths {
		chosen[p] = true
	}
	for _, f := range offered.findings {
		if chosen[f.Path] {
			req.Findings = append(req.Findings, f)
		} else {
			req.Skipped = append(req.Skipped, f.Path)
		}
	}
	return s.uninstall(func(tell func(core.Progress)) (*core.Record, *core.Report, error) {
		return s.env.Uninstall(context.Background(), req, tell)
	})
}

// uninstall runs a removal and answers with it and what is still there.
func (s *Server) uninstall(fn func(func(core.Progress)) (*core.Record, *core.Report, error)) (any, error) {
	var rep *core.Report
	v, err := s.exclusively(func() (*core.Record, error) {
		r, left, err := fn(s.begin())
		rep = left
		return r, err
	})
	o, ok := v.(outcome)
	if !ok {
		return nil, err
	}
	if rep != nil {
		key := "again:" + o.ID
		s.offer(key, rep.Profile.Name, rep, nil)
		o.Key, o.Left = key, rep
	}
	return o, nil
}

// more removes what a removal left for the person to decide.
func (s *Server) more(r *http.Request) (any, error) {
	in, err := body[struct {
		ID    string   `json:"id"`
		Paths []string `json:"paths"`
	}](r)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	offered := s.scans["again:"+in.ID]
	s.mu.Unlock()
	if offered == nil {
		return nil, errors.New("scan the app again first")
	}
	var fs []core.Finding
	for _, f := range offered.findings {
		if slices.Contains(in.Paths, f.Path) {
			fs = append(fs, f)
		}
	}
	return s.exclusively(func() (*core.Record, error) { return s.env.More(in.ID, fs) })
}

type outcome struct {
	*core.Record
	Held  int64  `json:"held"` // still in the Trash
	Gone  int    `json:"gone"` // how many of all are verifiably off the disk
	All   int    `json:"all"`
	Error string `json:"error,omitempty"`
	// Key and Left are what a check after the removal still found.
	Key  string       `json:"key,omitempty"`
	Left *core.Report `json:"left,omitempty"`
}

func sum(r *core.Record) outcome {
	o := outcome{Record: r, Held: r.Held()}
	o.Gone, o.All = r.Gone()
	return o
}

// exclusively makes sure only one operation moves files at a time.
func (s *Server) exclusively(fn func() (*core.Record, error)) (any, error) {
	if !s.job.TryLock() {
		return nil, errors.New("another removal is still running")
	}
	s.busy.Store(true)
	resume := s.stopSurvey() // it would be measuring what is about to go
	defer func() {
		s.busy.Store(false)
		s.job.Unlock()
		if resume {
			s.survey(false)
		}
	}()
	r, err := fn()
	if r == nil {
		return nil, err
	}
	s.mu.Lock()
	s.moves++
	s.volTime = time.Time{}
	clear(s.reports) // other apps' scans may mention what is gone
	for _, it := range r.Items {
		if s.disk != nil {
			switch {
			case it.State == core.Moved:
				s.disk.Move(it.Path, it.Trash)
			case it.State == core.Purged:
				s.disk.Forget(it.Path)
				s.disk.Forget(it.Trash)
			}
		}
	}
	s.mu.Unlock()
	if r.Profile != nil {
		s.ledger.Drop(r.Profile.Path)
	}
	s.ledger.Settle()
	s.env.SaveLedger(s.ledger)
	o := sum(r)
	if err != nil {
		o.Error = err.Error()
	}
	return o, nil
}

// erase deletes from the Trash what one removal put there.
func (s *Server) erase(r *http.Request) (any, error) {
	req, err := body[idRequest](r)
	if err != nil {
		return nil, err
	}
	return s.exclusively(func() (*core.Record, error) { return s.env.Erase(req.ID) })
}

// removed lists apps that can be looked for again.
func (s *Server) removed(*http.Request) (any, error) {
	type row struct {
		ID   string    `json:"id"`
		Name string    `json:"name"`
		When time.Time `json:"when"`
		Held int64     `json:"held"`
	}
	out := []row{}
	for _, r := range s.env.Removed(s.current()) {
		out = append(out, row{r.ID, r.Profile.Name, r.When, r.Held()})
	}
	return out, nil
}

func (s *Server) reveal(r *http.Request) (any, error) {
	req, err := body[pathRequest](r)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	known := false
	for _, sc := range s.scans {
		for _, f := range sc.findings {
			known = known || f.Path == req.Path
		}
	}
	if s.disk != nil && s.disk.Has(req.Path) {
		known = true
	}
	s.mu.Unlock()
	if !known {
		_, piece := s.world().Whose(req.Path)
		known = piece == req.Path
	}
	if !known || !strings.HasPrefix(req.Path, "/") {
		return nil, errors.New("unknown file")
	}
	_, err = s.env.Run("/usr/bin/open", "-R", req.Path)
	return true, err
}

func (s *Server) icon(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r.URL.Query().Get("t")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	path, png := r.URL.Query().Get("path"), []byte(nil)
	_, a, err := s.find(path)
	if c := s.current(); err != nil && c != nil {
		for _, x := range c.All() {
			if x.Path == path {
				a = x
			}
		}
	}
	if a != nil {
		png = s.env.Icon(a)
	}
	if png == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=3600")
	w.Write(png)
}
