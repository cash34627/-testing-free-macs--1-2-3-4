package core

import (
	"regexp"
	"strings"
	"unicode"
)

type matchKind int

const (
	noMatch matchKind = iota
	prefixMatch
	exactMatch
)

var identitySuffixes = []string{".plist", ".savedstate", ".binarycookies", ".sfl", ".sfl2", ".sfl3", ".sfl4", ".lockfile"}

// identity reduces a file name to the identifier it was derived from.
func identity(name string) string {
	low := strings.ToLower(name)
	for _, s := range identitySuffixes {
		if strings.HasSuffix(low, s) {
			return strings.TrimSuffix(low, s)
		}
	}
	return low
}

// idMatch compares a lower-case file identity to an app identifier. Prefix
// matches need three components: "com.acme" must not claim "com.acme.other".
func idMatch(ident, id string) matchKind {
	id = strings.ToLower(id)
	switch {
	case id == "" || ident == "":
		return noMatch
	case ident == id:
		return exactMatch
	case strings.Count(id, ".") >= 2 && strings.HasPrefix(ident, id+"."):
		return prefixMatch
	}
	return noMatch
}

var teamPrefix = regexp.MustCompile(`^[a-z0-9]{10}\.`)

// bestID finds the longest identifier of an app matching a file identity,
// looking through the "group." and team prefixes used by shared containers.
func bestID(ident string, ids []string) (matchKind, string) {
	forms := []string{ident}
	for f := ident; ; {
		if strings.HasPrefix(f, "group.") {
			f = f[6:]
		} else if teamPrefix.MatchString(f) {
			f = f[11:]
		} else {
			break
		}
		forms = append(forms, f)
	}
	kind, best := noMatch, ""
	for _, f := range forms {
		for _, id := range ids {
			if k := idMatch(f, id); k != noMatch && (len(id) > len(best) || (len(id) == len(best) && k > kind)) {
				kind, best = k, id
			}
		}
	}
	return kind, best
}

// fold reduces a name to its letters and digits so "Visual Studio Code" and
// "visual-studio-code" compare equal.
func fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// generic words are too common for a folder of that name to prove anything.
var generic = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`
		app apps application applications assistant audio backup beta browser cache client chat classic common
		community configuration console core data default desktop dev developer documents download downloader downloads
		editor electron engine extension extensions files finder framework free game games helper home installer
		launcher library lite local logs mac macos mail main manager media messages monitor music network nightly
		notes office photos pictures player plugins preferences prefs pro profiles python java python3 release
		reader recorder runtime server service services settings setup shared stable store studio support sync
		system temp terminal test tool tools uninstall uninstaller unity update updater user utilities utility
		video viewer wrapper applet droplet automator`) {
		generic[w] = true
	}
}

func distinctive(folded string) bool { return len([]rune(folded)) >= 4 && !generic[folded] }

// publicHosts are namespaces shared by unrelated developers.
var publicHosts = map[string]bool{"com.github": true, "io.github": true, "com.gitlab": true, "io.gitlab": true,
	"com.apple": true, "org.gnu": true, "com.example": true, "com.yourcompany": true, "com.electron": true,
	"org.sourceforge": true, "net.sourceforge": true, "com.googlecode": true, "com.unity": true, "com.wordpress": true}

// vendorOf returns "com.acme" for "com.acme.app".
func vendorOf(id string) string {
	p := strings.SplitN(strings.ToLower(id), ".", 3)
	if len(p) < 3 || p[0] == "" || p[1] == "" {
		return ""
	}
	v := p[0] + "." + p[1]
	if publicHosts[v] {
		return ""
	}
	return v
}

func vendorWord(id string) string {
	if v := vendorOf(id); v != "" {
		return fold(v[strings.Index(v, ".")+1:])
	}
	return ""
}

// folded returns the normalised names an app may use for its folders.
func (a *App) folded() map[string]bool {
	if a.names == nil {
		a.names = foldNames(a.BundleID, a.aliases)
	}
	return a.names
}

func (p *Profile) folded() map[string]bool { return foldNames(p.BundleID, p.Aliases) }

func foldNames(id string, aliases []string) map[string]bool {
	out := map[string]bool{}
	vendor := vendorWord(id)
	for _, n := range aliases {
		f := fold(n)
		if f == "" {
			continue
		}
		out[f] = true
		if vendor != "" && strings.HasPrefix(f, vendor) && len(f) > len(vendor) {
			out[strings.TrimPrefix(f, vendor)] = true
		}
	}
	return out
}
