package server

import (
	"context"
	"net/http"
	"sort"
	"time"

	"extirpate/internal/core"
)

const (
	surveyAge = time.Hour        // after this, an app is scanned again
	reportAge = 30 * time.Minute // until then, a scan can be shown as it is
)

// run is one pass over the apps on this Mac.
type run struct {
	cancel context.CancelFunc
	live   bool
	total  int
	done   int
	now    map[string]string // path to name, of those being scanned
	kept   time.Time         // when the results were last written to disk
}

type surveyAnswer struct {
	Running  bool                       `json:"running"`
	Total    int                        `json:"total"`
	Done     int                        `json:"done"`
	Now      []string                   `json:"now"`
	Finished *time.Time                 `json:"finished"` // nil until every app was scanned once
	Partial  bool                       `json:"partial"`  // done while macOS was hiding files
	Sizes    map[string]*core.Footprint `json:"sizes"`
}

func (s *Server) surveyState() surveyAnswer {
	out := surveyAnswer{Now: []string{}, Sizes: s.ledger.All()}
	for p, f := range out.Sizes {
		short := *f
		short.Own, short.Maybe = nil, nil // nobody needs those on screen
		out.Sizes[p] = &short
	}
	for _, l := range s.ledger.Strays() {
		f := l.Footprint()
		f.Own = nil
		out.Sizes[f.Path] = f
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.run; r != nil {
		out.Running, out.Total, out.Done = r.live, r.total, r.done
		for _, name := range r.now {
			out.Now = append(out.Now, name)
		}
		sort.Strings(out.Now)
	}
	t, partial := s.ledger.State()
	if !t.IsZero() {
		out.Finished = &t
	}
	out.Partial = partial
	return out
}

func (s *Server) startSurvey(r *http.Request) (any, error) {
	req, err := body[struct {
		All bool `json:"all"`
	}](r)
	if err != nil {
		return nil, err
	}
	s.survey(req.All)
	return s.surveyState(), nil
}

// stopSurvey ends the survey, if one is at work, and reports whether it was.
// What it found so far stays, and the next one carries on from there.
func (s *Server) stopSurvey() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil || !s.run.live {
		return false
	}
	s.run.cancel()
	s.run.live = false
	return true
}

// survey scans, in the background, every app whose size is not known or out
// of date.
func (s *Server) survey(all bool) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{cancel: cancel, live: true, now: map[string]string{}}
	s.mu.Lock()
	if s.run != nil && s.run.live {
		s.mu.Unlock()
		cancel()
		return
	}
	s.run = r
	s.mu.Unlock()
	go s.surveying(ctx, r, all)
}

func (s *Server) surveying(ctx context.Context, r *run, all bool) {
	defer func() {
		recover() // a survey is a convenience, and must not take the app along
		s.mu.Lock()
		r.live = false
		clear(r.now)
		s.mu.Unlock()
		r.cancel()
	}()
	if better := s.ledger.Began(s.env.Access()); all || better { // sizes from before macOS let us see everything
		s.ledger.Expire()
	}
	c := s.load()
	apps := c.All()
	s.ledger.Keep(apps)
	todo := s.ledger.Stale(apps, surveyAge)
	s.mu.Lock()
	r.total, r.done = len(apps), len(apps)-len(todo)
	s.mu.Unlock()

	err := s.env.Survey(ctx, c, todo, func(a *core.App) {
		s.mu.Lock()
		r.now[a.Path] = a.Name
		s.mu.Unlock()
	}, func(a *core.App, f *core.Footprint, rep *core.Report) {
		if ctx.Err() != nil {
			return
		}
		s.learned(a, f, rep)
		s.mu.Lock()
		delete(r.now, a.Path)
		r.done++
		due := time.Since(r.kept) > 2*time.Second
		if due {
			r.kept = time.Now()
		}
		s.mu.Unlock()
		if due {
			s.env.SaveLedger(s.ledger)
		}
	})
	if err == nil {
		s.ledger.Ended()
		s.gather()
	}
	s.env.SaveLedger(s.ledger)
}

// learned remembers the scan of an app.
func (s *Server) learned(a *core.App, f *core.Footprint, rep *core.Report) {
	s.ledger.Put(f)
	if rep != nil && !a.System {
		s.mu.Lock()
		s.reports[a.Path] = rep
		s.mu.Unlock()
	}
}

// recent returns a scan of the app that is new enough to be shown.
func (s *Server) recent(a *core.App) *core.Report {
	f := s.ledger.All()[a.Path]
	s.mu.Lock()
	defer s.mu.Unlock()
	if rep := s.reports[a.Path]; rep != nil && f.Fits(a) && time.Since(f.When) < reportAge {
		return rep
	}
	return nil
}
