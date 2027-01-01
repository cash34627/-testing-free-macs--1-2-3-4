package core

import (
	"path/filepath"
	"strings"
)

// unclaimed lists the app's identifiers that no other installed app uses.
func (s *scanner) unclaimed() []string {
	out := []string{}
	if s.p.Apple || s.p.Typed {
		return out
	}
	for _, id := range s.p.IDs {
		if other, stronger := s.rivalID(strings.ToLower(id), id); other == "" && !stronger && strings.Count(id, ".") >= 2 {
			out = append(out, id)
		}
	}
	return out
}

// spotlight finds files carrying the app's identifiers wherever they are.
func (s *scanner) spotlight() {
	if s.p.Apple {
		return
	}
	var terms []string
	for _, id := range s.p.IDs {
		if strings.Count(id, ".") >= 2 && len(terms) < 24 && !strings.ContainsAny(id, `"'*\`) {
			terms = append(terms, `kMDItemFSName == "*`+id+`*"c`, `kMDItemCFBundleIdentifier == "`+id+`"c`)
		}
	}
	question := strings.Join(terms, " || ")
	if question == "" || question == s.asked {
		return
	}
	s.asked = question
	out, err := s.env.Run("/usr/bin/mdfind", question)
	if err != nil {
		return
	}
	for _, p := range strings.Split(string(out), "\n") {
		if p == "" || s.covered(p) {
			continue
		}
		s.looked++
		ident := identity(filepath.Base(p))
		if isApp(p) {
			continue // other copies are dealt with separately
		}
		kind, mine := bestID(ident, s.p.IDs)
		if kind == noMatch || s.insideOther(p) || s.env.Allowed(p, s.p.IDs) != nil {
			continue
		}
		other, stronger := s.rivalID(ident, mine)
		if stronger {
			continue
		}
		if other != "" {
			s.add(p, CatOther, Possible, "Named with the app's identifier", "Also used by "+other)
		} else {
			s.add(p, CatOther, Likely, "Named with the app's identifier", "")
		}
	}
}

func (s *scanner) covered(p string) bool {
	for d := p; len(d) > 1; d = filepath.Dir(d) {
		if s.found[d] != nil || d == s.p.Path {
			return true
		}
	}
	return false
}

// insideOther reports whether a path is within another app's own folder.
func (s *scanner) insideOther(p string) bool {
	for d := filepath.Dir(p); len(d) > 1; d = filepath.Dir(d) {
		if isApp(d) || s.ownedByOther(filepath.Base(d)) {
			return true
		}
	}
	return false
}

// named reports whether a folder has exactly the app's name or identifier.
func (p *Profile) named(name string) bool {
	if kind, _ := bestID(identity(name), p.IDs); kind != noMatch {
		return true
	}
	names := p.folded()
	for _, f := range []string{fold(name), fold(versionSuffix.ReplaceAllString(name, ""))} {
		if names[f] && distinctive(f) {
			return true
		}
	}
	return false
}

// begins reports whether a folder's name starts with the app's whole name, as
// in "Winepress Games".
func (p *Profile) begins(name string) bool {
	words := strings.FieldsFunc(name, func(r rune) bool { return strings.ContainsRune(" -_", r) })
	names := p.folded()
	for i := 1; i < len(words); i++ {
		if f := fold(strings.Join(words[:i], "")); names[f] && distinctive(f) {
			return true
		}
	}
	return false
}

// personal looks in the person's own folders for one named after the app.
// It may hold their work, so it is shown but never selected.
func (s *scanner) personal() {
	if s.p.Apple {
		return
	}
	dirs := s.env.personalDirs()
	if !s.env.FullDiskAccess() {
		dirs = dirs[:1] // the others would make macOS interrupt with questions
	}
	for _, d := range dirs {
		for _, en := range s.list(d) {
			name, p := en.Name(), filepath.Join(d, en.Name())
			if !en.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(strings.ToLower(name), ".app") || !s.env.isPersonal(p) {
				continue
			}
			if s.p.named(name) || d == s.env.Home && s.p.begins(name) {
				s.add(p, CatData, Possible, "Has the app's name, in your own folders", "May hold things you made")
			}
		}
	}
}

// reliance warns when something else on this Mac needs the app.
func (e *Env) reliance(c *Catalog, a *App) []string {
	var out []string
	if a.Apple {
		out = append(out, "This app is made by Apple. You can get it back from the App Store, but macOS features that use it stop working until then.")
	}
	if dir, err := e.Run("/usr/bin/xcode-select", "-p"); err == nil && inside(strings.TrimSpace(string(dir)), a.Path) {
		out = append(out, "Developer tools such as Git and Homebrew run from inside this app. Without it they stop working until you install Apple's Command Line Tools.")
	}
	var users []string
	for _, dir := range []string{e.Lib("LaunchAgents"), e.P("/Library/LaunchAgents"), e.P("/Library/LaunchDaemons")} {
		entries, _ := e.ReadDir(dir)
		for _, en := range entries {
			j, ok := readJob(filepath.Join(dir, en.Name()))
			if !ok || !inside(j.Program, a.Path) {
				continue
			}
			for _, b := range c.Apps {
				if kind, _ := bestID(strings.ToLower(j.Label), b.ids()); b.Path != a.Path && b.BundleID != a.BundleID && kind != noMatch {
					users = append(users, b.Name)
				}
			}
		}
	}
	if users = unique(users); len(users) > 0 {
		out = append(out, strings.Join(users, " and ")+" runs part of this app in the background, and may stop working without it.")
	}
	return out
}
