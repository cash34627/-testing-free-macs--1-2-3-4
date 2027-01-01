package server

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"extirpate/internal/core"
)

type diskState struct {
	core.Volume
	Shares map[string]int64 `json:"shares"` // empty until the disk was measured
	Hidden []string         `json:"hidden"`
	When   any              `json:"when"`
	Home   string           `json:"home"`
	Root   string           `json:"root"`
}

func (s *Server) measured() *core.DiskMap {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disk
}

// volume asks macOS about the disk, which takes a moment. While someone looks
// around, the last answer will do, and keeps every number on screen in step.
func (s *Server) volume(fresh bool) core.Volume {
	s.mu.Lock()
	v, known := s.vol, !s.volTime.IsZero() && time.Since(s.volTime) < 5*time.Minute
	s.mu.Unlock()
	if fresh || !known {
		v = s.env.Volume()
		s.mu.Lock()
		s.vol, s.volTime = v, time.Now()
		s.mu.Unlock()
	}
	if m := s.measured(); m != nil {
		v = m.Complete(v)
	}
	return v
}

// diskNow gives the state of the startup disk with what is known so far.
func (s *Server) diskNow(*http.Request) (any, error) {
	d := diskState{Volume: s.volume(true), Home: s.env.Home, Root: s.env.Root, Hidden: []string{}}
	if m := s.measured(); m != nil {
		d.Shares, d.When = m.Shares(d.Volume), m.When
		for _, p := range m.Hidden {
			d.Hidden = append(d.Hidden, s.env.Pretty(p))
		}
	}
	return d, nil
}

func (s *Server) measure(r *http.Request) (any, error) {
	req, err := body[struct {
		Quiet bool `json:"quiet"` // in the background, without reporting progress
	}](r)
	if err != nil {
		return nil, err
	}
	tell := func(core.Progress) {}
	if !req.Quiet {
		tell = s.begin()
	}
	v := s.env.Volume()
	expected := max(v.Total-v.Free-v.System, 1)
	for {
		s.mu.Lock()
		before := s.moves
		s.mu.Unlock()
		m, err := s.env.Measure(r.Context(), func(files, bytes int64) {
			tell(core.Progress{Part: min(float64(bytes)/float64(expected), .98), Text: "Measuring", Looked: int(files)})
		})
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		same := s.moves == before && !s.busy.Load()
		if same {
			s.disk = m
		}
		s.mu.Unlock()
		if same {
			for _, p := range m.Stray() { // apps that nothing had told of before
				if _, _, err := s.find(p); err != nil {
					s.survey(false)
					break
				}
			}
			return s.diskNow(r)
		}
		time.Sleep(200 * time.Millisecond) // something was removed meanwhile, so the map is out of date
	}
}

// world puts together what is known about this Mac right now.
func (s *Server) world() *core.World {
	s.mu.Lock()
	c, m, gone := s.catalog, s.disk, s.trashed
	s.mu.Unlock()
	w := &core.World{Env: s.env, Catalog: c, Known: s.ledger.All(), Loose: s.ledger.Strays(), Gone: gone, Map: m, Volume: s.volume(false)}
	w.Index()
	return w
}

func (s *Server) look(r *http.Request) (any, error) {
	req, err := body[pathRequest](r)
	if err != nil {
		return nil, err
	}
	w := s.world()
	if req.Path == core.PlaceAll {
		return w.All(), nil
	}
	if app, ok := strings.CutPrefix(req.Path, core.PlaceApp); ok {
		return w.Inside(app)
	}
	return w.Open(req.Path)
}

// gather finds the software that none of the apps accounts for. That needs
// the scans of all apps, so it waits until there are some.
func (s *Server) gather() {
	s.mu.Lock()
	c, m, gone := s.catalog, s.disk, s.trashed
	s.mu.Unlock()
	if t, _ := s.ledger.State(); t.IsZero() || c == nil {
		return
	}
	size := func(string) int64 { return 0 }
	if m != nil {
		size = m.Size
	}
	s.ledger.SetLoose(s.env.Loose(c, s.ledger.All(), gone, size))
	s.env.SaveLedger(s.ledger)
}

func (s *Server) cleanup(*http.Request) (any, error) {
	m := s.measured()
	if m == nil {
		return nil, errors.New("measure the disk first")
	}
	groups := s.env.Cleanup(m)
	s.mu.Lock()
	for _, g := range groups {
		s.scans["clean:"+g.ID] = &scan{name: g.Title, findings: g.Items, files: true}
	}
	s.mu.Unlock()
	return groups, nil
}

// pickFile offers one file or folder of the map for removal.
func (s *Server) pickFile(r *http.Request) (any, error) {
	req, err := body[pathRequest](r)
	if err != nil {
		return nil, err
	}
	m := s.measured()
	if m == nil || !m.Has(req.Path) {
		return nil, errors.New("that file is not on the map")
	}
	if err := s.env.Removable(req.Path); err != nil {
		return nil, err
	}
	f := s.env.File(m, req.Path)
	s.mu.Lock()
	s.scans["file:"+req.Path] = &scan{name: filepath.Base(req.Path), findings: []core.Finding{f}, files: true}
	s.mu.Unlock()
	return map[string]any{"key": "file:" + req.Path, "finding": f}, nil
}
