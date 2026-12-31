package core

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"time"
)

// Uninstall removes what was chosen, then keeps looking until a full scan
// finds nothing more that is certainly the app's. It returns the record and
// what is still there: things that were declined, are uncertain, or refused.
func (e *Env) Uninstall(ctx context.Context, req Request, tell func(Progress)) (*Record, *Report, error) {
	say := func(part float64, text string) {
		if tell != nil {
			tell(Progress{Part: part, Text: text})
		}
	}
	if req.Files {
		say(.05, "Moving to the Trash")
	} else {
		say(.05, "Closing "+req.Name)
	}
	req.say = func(part float64, text string) { say(.1+.35*part, text) }
	r, err := e.Remove(req)
	if err != nil || r == nil {
		return r, nil, err
	}
	rep, err := e.sweep(ctx, r, say)
	say(1, "Done")
	return r, rep, err
}

func (e *Env) sweep(ctx context.Context, r *Record, say func(float64, string)) (*Report, error) {
	if r.Profile == nil || r.Files || e.Catalog().Installed(r.Profile.BundleID) != nil {
		return nil, nil // the person's own files, or an app that was only reset
	}
	const rounds = 4
	var rep *Report
	for round := 0; round < rounds; round++ {
		base, span := .45+.5*float64(round)/rounds, .5/rounds
		var err error
		rep, err = e.recheck(ctx, r, func(p Progress) {
			say(base+span*float64(p.Step)/float64(max(p.Steps, 1)), "Checking again: "+lowerFirst(p.Text))
		})
		if err != nil {
			return nil, err
		}
		var more []Finding
		for _, f := range rep.Findings {
			// Only what is beyond doubt goes without another look, and nothing
			// that would bring up a password prompt out of the blue.
			if !f.Left && !f.Admin && f.Confidence == Certain && f.Note != failedNote {
				more = append(more, f)
			}
		}
		if len(more) == 0 {
			break
		}
		say(base+span, "Removing what turned up")
		e.end(processesIn(e.places(r), e.processes()))
		if err := e.extend(r, more); err != nil {
			return rep, err
		}
		time.Sleep(settleTime)
	}
	var left []Finding
	for _, f := range rep.Findings {
		if exists(f.Path) {
			left = append(left, f)
		}
	}
	rep.Findings = append([]Finding{}, left...)
	return rep, nil
}

func lowerFirst(s string) string {
	if s == "" || strings.HasPrefix(s, "Spotlight") {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// More removes further findings of an earlier removal, into the same record.
func (e *Env) More(id string, fs []Finding) (*Record, error) {
	r, err := e.Record(id)
	if err != nil {
		return nil, err
	}
	if len(fs) == 0 {
		return nil, ErrUntouched{"Nothing was selected."}
	}
	for _, f := range fs {
		if err := e.permitted(f.Path, r.Profile, r.Files); err != nil {
			return nil, ErrUntouched{"Nothing was removed: " + e.Pretty(f.Path) + " can't be touched (" + err.Error() + ")."}
		}
	}
	e.end(processesIn(e.places(r), e.processes()))
	return r, e.extend(r, fs)
}

// extend adds to a removal. The record is written first, as always.
func (e *Env) extend(r *Record, fs []Finding) error {
	for _, f := range fs {
		it := e.item(f)
		it.Late = true
		r.Items = append(r.Items, it)
	}
	if err := e.save(r); err != nil {
		return err
	}
	err := e.rootStep(r)
	if err != nil {
		for i := range r.Items {
			if it := &r.Items[i]; it.Root && it.State == Pending {
				it.State, it.Error = Failed, explain(err)
			}
		}
	}
	if errors.Is(err, ErrCancelled) {
		if serr := e.save(r); serr != nil { // the rest may still go
			return serr
		}
	}
	e.moveRest(r, nil)
	e.Run("/usr/bin/killall", "cfprefsd")
	if serr := e.save(r); serr != nil {
		return serr
	}
	return err
}

// Gone checks the disk, not the record: how many of the removed things are
// really no longer where they were.
func (r *Record) Gone() (gone, all int) {
	for _, it := range r.Items {
		if it.State == Restored {
			continue
		}
		all++
		if !exists(it.Path) {
			gone++
		}
	}
	return gone, all
}

// end stops programs that outlived their files.
func (e *Env) end(ps []process) {
	for _, p := range ps {
		e.Kill(p.pid, syscall.SIGTERM)
	}
	if len(ps) > 0 {
		time.Sleep(quitPatience / 16)
	}
	for _, p := range ps {
		for _, now := range e.processes() {
			if now == p {
				e.Kill(p.pid, syscall.SIGKILL)
			}
		}
	}
}

// endJobs removes the app's background jobs from launchd's list. Deleting
// their files alone would leave them loaded until the next restart.
func (e *Env) endJobs(p *Profile) {
	if p == nil || p.Apple || len(p.Own) == 0 || exists(p.Path) {
		return
	}
	out, err := e.Run("/bin/launchctl", "list")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 || strings.HasPrefix(f[2], "application.") {
			continue
		}
		if kind, _ := bestID(strings.ToLower(f[2]), p.Own); kind != noMatch {
			e.Run("/bin/launchctl", "bootout", e.userDomain()+"/"+f[2])
		}
	}
}
