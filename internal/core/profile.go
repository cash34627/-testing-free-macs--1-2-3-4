package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Profile is everything that identifies an app. It outlives the app itself:
// a removal keeps it, so the Mac can be searched for leftovers again later.
type Profile struct {
	Path     string   `json:"path"` // empty when only a name was typed
	Name     string   `json:"name"`
	BundleID string   `json:"bundleId"`
	Version  string   `json:"version"`
	Apple    bool     `json:"apple,omitempty"`
	Store    bool     `json:"store,omitempty"`
	IDs      []string `json:"ids"`     // every identifier, the app's own first
	Aliases  []string `json:"aliases"` // names it uses for itself
	Groups   []string `json:"groups,omitempty"`
	Clouds   []string `json:"clouds,omitempty"`   // iCloud containers
	Folders  []string `json:"folders,omitempty"`  // exact names it configures, e.g. for its updater
	Mentions []string `json:"mentions,omitempty"` // folders named in its code: "caches/acme", or "caches/acme/" for a parent
	Packages []string `json:"packages,omitempty"` // installer receipts
	Own      []string `json:"own,omitempty"`      // identifiers no other installed app claims
	// Typed means the app is already gone and someone entered its name, so
	// nothing found may be selected for them.
	Typed bool `json:"typed,omitempty"`
}

func (a *App) profile() *Profile {
	p := &Profile{Path: a.Path, Name: a.Name, BundleID: a.BundleID, Version: a.Version, Apple: a.Apple, Store: a.Store,
		IDs: a.ids(), Groups: a.groups, Clouds: a.clouds}
	for _, n := range a.aliases {
		if n != "" {
			p.Aliases = append(p.Aliases, n)
		}
	}
	return p
}

// TypedProfile describes an app by whatever its former owner remembers:
// a name, or an identifier such as com.acme.app.
func TypedProfile(query string) *Profile {
	q := strings.TrimSpace(query)
	if strings.Count(q, ".") < 2 { // "Relay.app", but not "com.acme.app"
		q = strings.TrimSpace(strings.TrimSuffix(q, ".app"))
	}
	p := &Profile{Name: q, Aliases: []string{q}, Typed: true}
	if strings.Count(q, ".") >= 2 && !strings.Contains(q, " ") {
		p.BundleID, p.IDs, p.Aliases = q, []string{q}, []string{q[strings.LastIndex(q, ".")+1:]}
	}
	return p
}

// harvest studies the bundle for names the app gives to things outside it.
func (p *Profile) harvest(ctx context.Context) {
	if p.Path == "" || p.Apple {
		return
	}
	mentions, folders := map[string]bool{}, map[string]bool{}
	var budget int64 = 6 << 30
	filepath.WalkDir(p.Path, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || budget <= 0 {
			return fs.SkipAll
		}
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		switch strings.ToLower(d.Name()) {
		case "app-update.yml":
			if m := updaterCache.FindSubmatch(small(path)); m != nil {
				folders[string(m[1])] = true
			}
		case "app.asar":
			for _, n := range electronNames(path) {
				p.Aliases = append(p.Aliases, n)
			}
		}
		if filepath.Base(filepath.Dir(path)) == "app" && d.Name() == "package.json" {
			p.Aliases = append(p.Aliases, packageNames(small(path))...)
		}
		if worthReading(path, info) {
			budget -= info.Size()
			readMentions(ctx, path, mentions)
		}
		return nil
	})
	// Launch items registered from inside the bundle are named by label.
	for _, dir := range []string{"LaunchAgents", "LaunchDaemons"} {
		jobs, _ := filepath.Glob(filepath.Join(escapeGlob(p.Path), "Contents/Library", dir, "*.plist"))
		for _, j := range jobs {
			if job, ok := readJob(j); ok && strings.Count(job.Label, ".") >= 2 && !foreignID(job.Label) {
				p.learn(job.Label)
			}
		}
	}
	if len(mentions) <= 80 { // an app naming more folders than that is listing other people's
		p.Mentions = keys(mentions)
	}
	p.Folders = keys(folders)
	p.Aliases = unique(p.Aliases)
}

var updaterCache = regexp.MustCompile(`(?m)^updaterCacheDirName:\s*['"]?([\w .@-]{3,80}?)['"]?\s*$`)

func small(path string) []byte {
	if st, err := os.Stat(path); err != nil || st.Size() > 1<<20 {
		return nil
	}
	b, _ := os.ReadFile(path)
	return b
}

func packageNames(data []byte) (out []string) {
	var pkg struct{ Name, ProductName string }
	json.Unmarshal(data, &pkg)
	for _, n := range []string{pkg.ProductName, pkg.Name} {
		if n = n[strings.LastIndex(n, "/")+1:]; n != "" {
			out = append(out, n)
		}
	}
	return out
}

// electronNames reads the package description at the root of an app.asar.
// Electron names an app's data folder after it, not after the bundle.
func electronNames(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	head := make([]byte, 16)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil
	}
	pickle, length := binary.LittleEndian.Uint32(head[4:]), binary.LittleEndian.Uint32(head[12:])
	if length == 0 || length > 64<<20 {
		return nil
	}
	index := make([]byte, length)
	if _, err := io.ReadFull(f, index); err != nil {
		return nil
	}
	var tree struct {
		Files map[string]struct {
			Offset string
			Size   int64
		}
	}
	if json.Unmarshal(index, &tree) != nil {
		return nil
	}
	e, ok := tree.Files["package.json"]
	var off int64
	for _, c := range e.Offset {
		if c < '0' || c > '9' {
			return nil
		}
		off = off*10 + int64(c-'0')
	}
	if !ok || e.Size <= 0 || e.Size > 1<<20 {
		return nil
	}
	data := make([]byte, e.Size)
	if _, err := f.ReadAt(data, 8+int64(pickle)+off); err != nil {
		return nil
	}
	return packageNames(data)
}

func worthReading(path string, info fs.FileInfo) bool {
	if info.Size() < 64 {
		return false
	}
	if info.Mode()&0o111 != 0 {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".asar", ".js", ".cjs", ".mjs", ".json", ".plist", ".sh", ".py", ".rb", ".dylib", ".jar", ".applescript", ".scpt", ".yml", ".yaml", ".toml", ".cfg", ".conf", "":
		return true
	}
	return false
}

// readMentions looks for paths such as ~/Library/Caches/Acme in a file.
func readMentions(ctx context.Context, path string, out map[string]bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	const chunk, overlap = 4 << 20, 512
	buf := make([]byte, chunk+overlap)
	kept := 0
	for ctx.Err() == nil {
		n, err := io.ReadFull(f, buf[kept:])
		data := buf[:kept+n]
		for at := 0; ; {
			i := bytes.Index(data[at:], []byte("Library/"))
			if i < 0 {
				break
			}
			at += i + len("Library/")
			if m := mention(data[at:min(at+300, len(data))]); m != "" {
				out[m] = true
				if strings.Count(m, "/") == 2 { // also note the outer folder, as "caches/acme/"
					out[m[:strings.LastIndex(m, "/")+1]] = true
				}
			}
		}
		if err != nil {
			return
		}
		kept = copy(buf, data[len(data)-overlap:])
	}
}

var mentionRoots = []string{"Application Support", "Caches", "Logs", "Preferences"}

func mention(b []byte) string {
	for _, root := range mentionRoots {
		rest, ok := bytes.CutPrefix(b, []byte(root+"/"))
		if !ok {
			continue
		}
		end := bytes.IndexFunc(rest, func(r rune) bool {
			return r < ' ' || strings.ContainsRune("\"'`:;,<>|\\*?%${}()[]\uFFFD", r)
		})
		if end < 0 {
			return ""
		}
		parts := strings.Split(strings.Trim(string(rest[:end]), "/ "), "/")
		if len(parts) > 2 {
			parts = parts[:2]
		}
		for _, p := range parts {
			if p == "" || len(p) > 80 || strings.HasPrefix(p, ".") {
				return ""
			}
		}
		return strings.ToLower(root + "/" + strings.Join(parts, "/"))
	}
	return ""
}

// learn adds an identifier discovered along the way.
func (p *Profile) learn(id string) bool {
	for _, have := range p.IDs {
		if strings.EqualFold(have, id) {
			return false
		}
	}
	p.IDs = append(p.IDs, id)
	return true
}

// foreignID reports identifiers that never prove ownership.
func foreignID(id string) bool {
	low := strings.ToLower(id)
	return strings.HasPrefix(low, "com.apple.") || sharedComponent(low)
}

func unique(in []string) []string {
	seen, out := map[string]bool{}, []string{}
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// bundlesInside lists the identifiers of programs stored in a folder.
func bundlesInside(dir string) []string {
	ids := map[string]bool{}
	seen := 0
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if seen++; err != nil || seen > 40000 {
			return fs.SkipAll
		}
		if d.IsDir() {
			if rel, _ := filepath.Rel(dir, p); strings.Count(rel, "/") > 6 {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() == "Info.plist" && filepath.Base(filepath.Dir(p)) == "Contents" {
			var in infoPlist
			if readPlist(p, &in) == nil && strings.Count(in.ID, ".") >= 2 && !foreignID(in.ID) {
				ids[in.ID] = true
			}
		}
		return nil
	})
	out := keys(ids)
	sort.Strings(out)
	return out
}
