package core

import (
	"context"
	"errors"
	"slices"
)

const failedNote = "Could not be removed last time"

// Recheck searches the Mac again for an app that was removed earlier. It
// returns the files that are still there, whether they were overlooked,
// unticked at the time, or recreated since.
func (e *Env) Recheck(ctx context.Context, id string, tell func(Progress)) (*Report, error) {
	r, err := e.Record(id)
	if err != nil {
		return nil, err
	}
	return e.recheck(ctx, r, tell)
}

func (e *Env) recheck(ctx context.Context, r *Record, tell func(Progress)) (*Report, error) {
	if r.Profile == nil {
		return nil, errors.New("this removal was not for one particular app, so there is nothing to look for")
	}
	p := *r.Profile
	p.IDs = append([]string{}, p.IDs...)
	c := e.Catalog()
	if a := c.Installed(p.BundleID); a != nil {
		return nil, errors.New(a.Name + " is installed. Choose it under Apps instead")
	}
	rep, err := e.ScanProfile(ctx, c, &p, tell)
	if err != nil {
		return nil, err
	}
	declined := map[string]bool{}
	for _, it := range r.Items {
		if it.State == Failed {
			declined[it.Path] = true
		}
	}
	for i := range rep.Findings {
		f := &rep.Findings[i]
		f.Left = slices.Contains(r.Skipped, f.Path)
		for _, it := range r.Items {
			if it.Path == f.Path && (it.State == Moved || it.State == Purged) {
				f.Note = "Came back after it was removed"
			}
		}
		if declined[f.Path] {
			f.Note = failedNote
		}
	}
	// A program can outlive its files. Say so, because it may recreate them.
	if len(processesIn(e.places(r), e.processes())) > 0 {
		rep.Warnings = append(rep.Warnings, "Part of the app is still running in the background. Restart your Mac, then check again.")
	}
	return rep, nil
}

// Search looks for an app that was deleted without Extirpate, by its name.
func (e *Env) Search(ctx context.Context, query string, tell func(Progress)) (*Report, error) {
	p := TypedProfile(query)
	if len(fold(p.Name)) < 3 {
		return nil, errors.New("enter at least three letters of the app's name")
	}
	c := e.Catalog()
	for _, a := range c.Apps {
		if a.folded()[fold(p.Name)] || containsFold(p.IDs, a.BundleID) {
			return nil, errors.New(a.Name + " is still installed. Choose it under Apps to remove it with everything it has")
		}
	}
	return e.ScanProfile(ctx, c, p, tell)
}
