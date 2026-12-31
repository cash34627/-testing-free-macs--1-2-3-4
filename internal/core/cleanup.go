package core

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Group is a set of things on the disk that can usually go.
type Group struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	Text  string    `json:"text"`
	Size  int64     `json:"size"`
	Items []Finding `json:"items"`
}

// Cleanup suggests what to delete besides apps. Nothing is ever preselected.
func (e *Env) Cleanup(m *DiskMap) []Group {
	kids := func(dir string) (out []string) {
		entries, _ := e.ReadDir(dir)
		for _, en := range entries {
			if en.Name() != ".DS_Store" && en.Name() != ".localized" {
				out = append(out, filepath.Join(dir, en.Name()))
			}
		}
		return out
	}
	some := func(paths ...string) (out []string) {
		for _, p := range paths {
			if exists(p) {
				out = append(out, p)
			}
		}
		return out
	}
	home := func(p string) string { return filepath.Join(e.Home, p) }
	downloads := kids(home("Downloads"))
	var installers, old []string
	for _, p := range downloads {
		st, err := os.Lstat(p)
		switch ext := strings.ToLower(filepath.Ext(p)); {
		case err != nil:
		case isInstaller(p) || ext == ".iso" || ext == ".xip" || ext == ".ipsw":
			installers = append(installers, p)
		case time.Since(st.ModTime()) > 90*24*time.Hour && !strings.HasPrefix(filepath.Base(p), "."):
			old = append(old, p)
		}
	}
	taken := map[string]bool{}
	for _, p := range append(append([]string{}, downloads...), kids(home(".Trash"))...) {
		taken[p] = true
	}
	var large []string
	for _, p := range m.Large {
		if !taken[p] && !inside(p, home(".Trash")) {
			large = append(large, p)
		}
	}

	groups := []Group{
		{ID: "trash", Title: "Trash", Text: "Files you already threw away. These are deleted for good.", Items: findings(kids(home(".Trash")))},
		{ID: "caches", Title: "App caches", Text: "Copies that apps make again when they need them.", Items: findings(append(kids(e.Lib("Caches")), kids(e.P("/Library/Caches"))...))},
		{ID: "logs", Title: "Logs and crash reports", Text: "Records of past activity.", Items: findings(append(append(kids(e.Lib("Logs")), kids(e.Lib("Logs/DiagnosticReports"))...), kids(e.P("/Library/Logs"))...))},
		{ID: "installers", Title: "Installers", Text: "Disk images and packages in Downloads. You can download them again.", Items: findings(installers)},
		{ID: "downloads", Title: "Old downloads", Text: "In Downloads and unchanged for three months.", Items: findings(old)},
		{ID: "backups", Title: "iPhone and iPad backups", Text: "Kept on this Mac by Finder. Delete one only if you have a newer backup.", Items: e.backups(kids)},
		{ID: "updates", Title: "iPhone and iPad software", Text: "Old update files.", Items: findings(append(kids(e.Lib("iTunes/iPhone Software Updates")), kids(e.Lib("iTunes/iPad Software Updates"))...))},
		{ID: "developer", Title: "Xcode files", Text: "Build results and device files. Xcode makes them again, except archives.",
			Items: findings(append(append(kids(e.Lib("Developer/Xcode/DerivedData")), kids(e.Lib("Developer/Xcode/Archives"))...),
				append(kids(e.Lib("Developer/Xcode/iOS DeviceSupport")), some(e.Lib("Developer/CoreSimulator/Caches"))...)...))},
		{ID: "packages", Title: "Developer downloads", Text: "Packages that command-line tools fetch again when needed.",
			Items: findings(append(some(home(".npm/_cacache"), home(".gradle/caches"), home(".cargo/registry"), home("go/pkg/mod"), home(".cocoapods/repos"),
				home(".pnpm-store"), home(".yarn/cache"), home(".bun/install/cache"), home(".m2/repository")), kids(home(".cache"))...))},
		{ID: "large", Title: "Large files", Text: "Over 100 MB, in your own folders.", Items: findings(large)},
	}
	out := []Group{}
	for _, g := range groups {
		var keep []Finding
		for _, f := range g.Items {
			if e.Removable(f.Path) == nil {
				keep = append(keep, f)
			}
		}
		parallel(len(keep), 8, func(i int) {
			f := &keep[i]
			f.Display, f.Admin = e.Pretty(f.Path), e.needsAdmin(f.Path)
			if f.Size = m.size(f.Path); f.Size == 0 {
				f.Size = DiskUsage(f.Path)
			}
			if st, err := os.Lstat(f.Path); err == nil && f.Reason == "" {
				f.Reason = "Changed " + st.ModTime().Format("2 Jan 2006")
			}
		})
		sort.Slice(keep, func(i, j int) bool { return keep[i].Size > keep[j].Size })
		for _, f := range keep {
			g.Size += f.Size
		}
		if g.Items = keep; len(keep) > 0 {
			out = append(out, g)
		}
	}
	return out
}

func findings(paths []string) (out []Finding) {
	for _, p := range paths {
		out = append(out, Finding{Path: p, Category: CatOther, Confidence: Possible})
	}
	return out
}

// backups names each device backup, which on disk is only a serial number.
func (e *Env) backups(kids func(string) []string) (out []Finding) {
	for _, p := range kids(e.Lib("Application Support/MobileSync/Backup")) {
		var info struct {
			Device string    `plist:"Device Name"`
			Last   time.Time `plist:"Last Backup Date"`
		}
		f := Finding{Path: p, Category: CatOther, Confidence: Possible, Reason: "Backup of an unknown device"}
		if readPlist(filepath.Join(p, "Info.plist"), &info) == nil && info.Device != "" {
			f.Reason = "Backup of " + info.Device + " from " + info.Last.Format("2 Jan 2006")
		}
		out = append(out, f)
	}
	return out
}
