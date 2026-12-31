package core

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Orphan is a group of files whose app is no longer installed.
type Orphan struct {
	ID       string    `json:"id"`
	Size     int64     `json:"size"`
	Findings []Finding `json:"findings"`
}

var reverseDNS = regexp.MustCompile(`^(com|org|net|io|co|app|dev|me|us|uk|de|fr|eu|ch|nl|jp|cn|ru|se|it|at|ca|au|tv|ai|so|sh|im|cc|xyz|info|edu)\.[a-z0-9_-]+\.[a-z0-9_.-]+$`)

// Orphans lists leftovers of apps that are gone. It considers only files named
// with a full app identifier, and drops anything from a developer who still
// has software installed. Nothing is preselected.
func (e *Env) Orphans(c *Catalog) []Orphan {
	vendors := map[string]bool{"homebrew.mxcl": true}
	var ids []string
	groups := map[string]bool{}
	for _, a := range append(append([]*App{}, c.Apps...), c.Others...) {
		for _, id := range a.ids() {
			ids = append(ids, id)
			if v := vendorOf(id); v != "" {
				vendors[v] = true
			}
		}
		for _, g := range a.groups {
			groups[strings.ToLower(g)] = true
		}
	}

	byID := map[string]*Orphan{}
	for _, l := range e.locations() {
		if filepath.Base(l.dir) == "DiagnosticReports" || filepath.Base(l.dir) == "Shared" {
			continue
		}
		entries, _ := os.ReadDir(l.dir)
		for _, en := range entries {
			path := filepath.Join(l.dir, en.Name())
			ident := identity(en.Name())
			if l.sandbox {
				if id := containerIdentity(path, en.Name()); id != "" {
					ident = strings.ToLower(id)
				}
				if groups[ident] {
					continue
				}
			}
			for {
				if strings.HasPrefix(ident, "group.") {
					ident = ident[6:]
				} else if teamPrefix.MatchString(ident) {
					ident = ident[11:]
				} else {
					break
				}
			}
			if !reverseDNS.MatchString(ident) || sharedComponent(ident) || ofMac(ident) || strings.HasPrefix(ident, "com.apple.") {
				continue
			}
			if v := vendorOf(ident); v != "" && vendors[v] {
				continue
			}
			if kind, _ := bestID(ident, ids); kind != noMatch {
				continue
			}
			reason, label := "No installed app uses this identifier", ""
			if l.launchd {
				j, ok := readJob(path)
				if !ok || j.Program == "" || (filepath.IsAbs(j.Program) && exists(j.Program)) || !filepath.IsAbs(j.Program) {
					continue // still runs something, so it is not abandoned
				}
				reason, label = "Tries to start a program that no longer exists", j.Label
			}
			if filepath.Base(l.dir) == "PrivilegedHelperTools" && e.toolInUse(path) {
				continue
			}
			if e.Allowed(path, nil) != nil {
				continue
			}
			parts := strings.SplitN(ident, ".", 4)
			key := strings.Join(parts[:3], ".")
			o := byID[key]
			if o == nil {
				o = &Orphan{ID: key}
				byID[key] = o
			}
			o.Findings = append(o.Findings, Finding{Path: path, Category: l.cat, Confidence: Possible, Reason: reason, label: label})
		}
	}

	out := []Orphan{}
	for _, o := range byID {
		e.finish(o.Findings)
		for _, f := range o.Findings {
			o.Size += f.Size
		}
		out = append(out, *o)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Size != out[j].Size {
			return out[i].Size > out[j].Size
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// toolInUse reports whether a daemon still runs a privileged tool.
func (e *Env) toolInUse(tool string) bool {
	jobs, _ := filepath.Glob(filepath.Join(e.P("/Library/LaunchDaemons"), "*.plist"))
	for _, p := range jobs {
		if j, ok := readJob(p); ok && j.Program == tool {
			return true
		}
	}
	return false
}
