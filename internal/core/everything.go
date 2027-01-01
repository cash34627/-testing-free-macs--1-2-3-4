package core

import (
	"errors"
	"path/filepath"
	"sort"
	"strings"
)

// Everything on the startup disk, by what it belongs to. Each byte counts
// once: an app stands for all its files, wherever they are, and what belongs
// to no app is listed by folder.

// Kinds of things, in the order they appear in the bar.
const (
	ThingApp   = "app"
	ThingLoose = "loose"
	ThingYours = "yours"
	ThingMac   = "system"
	ThingBuilt = "builtin"
	ThingRest  = "rest"
)

// Places that only exist in Extirpate.
const (
	PlaceAll = "all:"
	PlaceApp = "app:" // followed by the path of the app
)

// Crumb is one step of the way to a place.
type Crumb struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// World is what is known about this Mac. The map may still be missing.
type World struct {
	Env     *Env
	Catalog *Catalog
	Known   map[string]*Footprint
	Loose   []*Loose
	Gone    []*App // thrown away in Finder
	Map     *DiskMap
	Volume  Volume

	owners map[string]*Owner
	pieces map[string]Piece
}

// Index prepares the question of whose a path is.
func (w *World) Index() {
	w.owners, w.pieces = map[string]*Owner{}, map[string]Piece{}
	claim := func(o *Owner, x Piece) {
		if w.owners[x.Path] == nil {
			w.owners[x.Path], w.pieces[x.Path] = o, x
		}
	}
	if w.Catalog != nil {
		for _, a := range w.Catalog.All() {
			f := w.Known[a.Path]
			if f == nil {
				continue
			}
			if a.Nested && w.housed(a.Path) {
				continue // its owner is the software it is a part of
			}
			o := &Owner{Path: a.Path, Name: a.Name, Fixed: a.System || a.Nested}
			claim(o, Piece{a.Path, CatApp, f.App})
			for _, x := range f.Own {
				claim(o, x)
			}
		}
	}
	for _, l := range w.Loose {
		o := &Owner{Path: l.Path(), Name: l.Name}
		for _, x := range l.Parts {
			claim(o, x)
		}
	}
}

// housed reports whether an app is inside something that belongs to other
// software as a whole.
func (w *World) housed(p string) bool {
	for _, l := range w.Loose {
		if l.holds(p) {
			return true
		}
	}
	for path, f := range w.Known {
		if path == p {
			continue
		}
		if inside(p, path) {
			return true
		}
		for _, x := range f.Own {
			if inside(p, x.Path) {
				return true
			}
		}
	}
	return false
}

// Whose finds the software that a path belongs to, and the piece of it that
// the path is, or is in.
func (w *World) Whose(p string) (*Owner, string) {
	if !filepath.IsAbs(p) {
		return nil, ""
	}
	for d := p; len(d) > 1; d = filepath.Dir(d) {
		if o := w.owners[d]; o != nil {
			return o, d
		}
	}
	return nil, ""
}

// Find returns a path's owner by the path the owner itself goes by.
func (w *World) parts(path string) (name string, list []Piece, ok bool) {
	for _, l := range w.Loose {
		if l.Path() == path {
			return l.Name, l.Parts, true
		}
	}
	f := w.Known[path]
	if f == nil || w.Catalog == nil {
		return "", nil, false
	}
	for _, a := range w.Catalog.All() {
		if a.Path == path {
			return a.Name, append([]Piece{{a.Path, CatApp, f.App}}, f.Own...), true
		}
	}
	return "", nil, false
}

// tiles previews what software consists of. Where one folder is most of it,
// what is in there says more than its name does. The map must not be locked.
func (w *World) tiles(list []Piece) (out []Tile) {
	var all int64
	for _, x := range list {
		all += x.Size
	}
	var open []Piece
	for _, x := range list {
		if inner := w.opened(x); x.Cat != CatApp && x.Size > all/2 && len(inner) > 1 {
			open = append(open, inner...)
		} else {
			open = append(open, x)
		}
	}
	list = open
	sort.SliceStable(list, func(i, j int) bool { return list[i].Size > list[j].Size })
	for i, x := range list {
		if i == 10 || x.Size < smallest {
			break
		}
		out = append(out, Tile{Name: filepath.Base(x.Path), Size: x.Size, Kind: string(x.Cat)})
	}
	return out
}

// opened lists the larger things in a folder as if each were a piece.
func (w *World) opened(x Piece) (out []Piece) {
	if w.Map == nil {
		return nil
	}
	w.Map.mu.Lock()
	defer w.Map.mu.Unlock()
	if chain := w.Map.find(x.Path); chain != nil {
		for _, k := range last(chain).Kids {
			out = append(out, Piece{filepath.Join(x.Path, k.Name), x.Cat, k.Size})
		}
	}
	return out
}

// ownLine is how large a folder that belongs to nothing else has to be to be
// listed by itself.
const ownLine = 50 << 20

// All lists everything on the disk. Together the entries make up what is used.
func (w *World) All() *Folder {
	e, f := w.Env, &Folder{Path: PlaceAll, Entries: []Entry{}, Trail: []Crumb{{PlaceAll, "This Mac"}}}
	used := w.Volume.Total - w.Volume.Free - w.Volume.Spare
	if w.Catalog != nil {
		for _, a := range w.Catalog.Apps {
			en := Entry{Path: a.Path, Name: a.Name, Kind: ThingApp, App: true, Open: true}
			if x := w.Known[a.Path]; x != nil {
				en.Size, en.Files, en.Known = x.Total(), x.Items+1, true
				if a.Disk != "" {
					en.Size -= x.App // it takes up no space here
				}
				en.Kids = w.tiles(append([]Piece{{a.Path, CatApp, en.Size - x.Files}}, x.Own...))
			}
			f.Entries = append(f.Entries, en)
		}
		for _, a := range w.Catalog.System {
			// The app itself is counted as macOS, whose disk it is on.
			if x := w.Known[a.Path]; x != nil && x.Files >= smallest {
				f.Entries = append(f.Entries, Entry{Path: a.Path, Name: a.Name, Size: x.Files, Files: x.Items, Known: true, Kind: ThingBuilt, App: true, Open: true,
					Why: "comes with macOS and can't be uninstalled", Kids: w.tiles(x.Own)})
			}
		}
	}
	for _, l := range w.Loose {
		f.Entries = append(f.Entries, Entry{Path: l.Path(), Name: l.Name, Size: l.Size(), Files: len(l.Parts), Known: true, Kind: ThingLoose, App: true, Open: true, Kids: w.tiles(l.Parts)})
	}
	if w.Map == nil {
		if w.Volume.System > 0 {
			f.Entries = append(f.Entries, Entry{Path: PlaceSystem, Name: w.Volume.OS, Size: w.Volume.System, Kind: ThingMac, Known: true, Why: "This is macOS itself"})
		}
		w.total(f, used, "Not measured yet")
		return f
	}

	m := w.Map
	m.mu.Lock()
	defer m.mu.Unlock()
	mixed, taken := m.mixed(), w.taken()
	placed := map[string]int64{} // what is listed already, by path
	put := func(p, name, kind string) {
		chain := m.find(p)
		if chain == nil {
			return
		}
		n := last(chain)
		en := m.entry(p, n, mixed)
		if en.Size -= taken(p); en.Size < smallest {
			return
		}
		if name != "" {
			en.Name = name
		}
		en.Kind, en.Known, en.App = kind, true, false
		for i := range en.Kids {
			en.Kids[i].Size -= taken(filepath.Join(p, en.Kids[i].Name))
			en.Kids[i].Kind = kind
		}
		en.Kids = keepLarge(en.Kids)
		placed[p] = en.Size
		f.Entries = append(f.Entries, en)
	}
	if home := m.find(e.Home); home != nil {
		for _, k := range append([]*Node{}, last(home).Kids...) {
			p := filepath.Join(e.Home, k.Name)
			if k.Name == ".Trash" {
				put(p, "Trash", ThingYours)
			} else if !strings.HasPrefix(k.Name, ".") && k.Name != "Library" && k.Name != "Applications" && w.owners[p] == nil {
				put(p, "", ThingYours)
			}
		}
	}
	put(e.Lib("Mobile Documents"), "iCloud Drive", ThingYours)
	put(e.Lib("CloudStorage"), "Synced folders", ThingYours)
	put(e.Lib("Application Support/MobileSync"), "iPhone and iPad backups", ThingYours)
	put(e.P("/Users/Shared"), "Shared folder", ThingYours)
	put(e.Lib("Developer"), "Xcode’s files", ThingRest)
	put(e.P("/opt/homebrew"), "Homebrew", ThingRest)
	put(e.P("/usr/local"), "Command-line tools", ThingRest)
	// Of what remains, each large folder is listed by its own name.
	split := map[string]bool{e.P("/private"): true, e.P("/private/var"): true, e.P("/Library/Developer"): true, e.P("/Library/Caches"): true,
		e.Lib("Caches"): true, e.Lib("Containers"): true, e.Lib("Group Containers"): true}
	var spread func(p string, n *Node)
	spread = func(p string, n *Node) {
		for _, k := range append([]*Node{}, n.Kids...) {
			at := filepath.Join(p, k.Name)
			if _, done := placed[at]; done || k.Size < ownLine || w.owners[at] != nil {
				continue
			}
			if mixed[at] || split[at] {
				spread(at, k)
				continue
			}
			left := k.Size - taken(at)
			for x, size := range placed {
				if inside(x, at) {
					left -= size
				}
			}
			if left >= ownLine {
				put(at, "", ThingRest)
			}
		}
	}
	spread(e.Root, m.Root)
	for _, en := range m.system(w.Volume) {
		en.Known = true
		f.Entries = append(f.Entries, en)
	}
	w.total(f, used, "Everything else")
	return f
}

func keepLarge(in []Tile) (out []Tile) {
	for _, t := range in {
		if t.Size >= smallest {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

// taken returns how much inside a folder belongs to software.
func (w *World) taken() func(string) int64 {
	return func(p string) (n int64) {
		for x, piece := range w.pieces {
			if (x == p || inside(x, p)) && !w.within(x) {
				n += piece.Size
			}
		}
		return n
	}
}

// within reports whether a piece is part of another piece.
func (w *World) within(p string) bool {
	for d := filepath.Dir(p); len(d) > 1; d = filepath.Dir(d) {
		if w.owners[d] != nil {
			return true
		}
	}
	return false
}

// total sorts a list, and adds what is used beyond it.
func (w *World) total(f *Folder, used int64, rest string) {
	for _, en := range f.Entries {
		f.Size += en.Size
	}
	if used-f.Size >= smallest {
		f.Entries = append(f.Entries, Entry{Path: w.Env.Root, Name: rest, Size: used - f.Size, Known: true, Kind: ThingRest, Open: w.Map != nil,
			Why: "many smaller files and folders, which macOS and several apps share"})
		f.Size = used
	}
	sort.SliceStable(f.Entries, func(i, j int) bool { return f.Entries[i].Size > f.Entries[j].Size })
}

// Inside lists what one app or program consists of.
func (w *World) Inside(path string) (*Folder, error) {
	name, list, ok := w.parts(path)
	if !ok {
		return nil, errors.New("that is no longer on this Mac")
	}
	o := &Owner{Path: path, Name: name}
	f := &Folder{Path: PlaceApp + path, Entries: []Entry{}, Owner: o, Trail: []Crumb{{PlaceAll, "This Mac"}, {PlaceApp + path, name}}}
	for _, x := range list {
		en := Entry{Path: x.Path, Name: filepath.Base(x.Path), Size: x.Size, Files: 1, Known: true, Kind: string(x.Cat), Owner: w.owners[x.Path]}
		if w.Map != nil {
			w.Map.mu.Lock()
			if chain := w.Map.find(x.Path); chain != nil {
				n := last(chain)
				en.Open, en.Files = n.Dir && len(n.Kids) > 0, n.Files
				for i, k := range n.Kids {
					if i == 14 {
						break
					}
					en.Kids = append(en.Kids, Tile{Name: k.Name, Size: k.Size, Kind: string(x.Cat)})
				}
			}
			w.Map.mu.Unlock()
		}
		f.Size += x.Size
		f.Entries = append(f.Entries, en)
	}
	sort.SliceStable(f.Entries, func(i, j int) bool { return f.Entries[i].Size > f.Entries[j].Size })
	return f, nil
}

// Open lists a folder, and says how one gets there.
func (w *World) Open(p string) (f *Folder, err error) {
	e := w.Env
	if w.Map == nil {
		return nil, errors.New("the disk is still being measured")
	}
	switch p {
	case PlaceSystem:
		f = LookSystem(w.Volume)
		f.Trail = []Crumb{{PlaceAll, "This Mac"}, {p, w.Volume.OS}}
	case e.Root:
		f, err = w.Map.Whole(w.Volume)
		if err == nil {
			f.Trail = []Crumb{{PlaceAll, "This Mac"}, {p, "All folders"}}
		}
	default:
		f, err = w.Map.Look(p)
	}
	if err != nil {
		return nil, err
	}
	if f.Trail == nil {
		f.Trail = []Crumb{{PlaceAll, "This Mac"}}
		o, from := w.Whose(p)
		switch {
		case o != nil:
			f.Owner = o
			f.Trail = append(f.Trail, Crumb{PlaceApp + o.Path, o.Name})
			from = filepath.Dir(from)
		case inside(p, e.Home) && !inside(p, e.Lib()) && p != e.Lib() && !strings.HasPrefix(strings.TrimPrefix(p, e.Home), "/."), inside(p, e.trash()), p == e.trash():
			from = e.Home
		default:
			f.Trail, from = append(f.Trail, Crumb{e.Root, "All folders"}), e.Root
		}
		at := from
		for _, part := range strings.Split(strings.Trim(strings.TrimPrefix(p, from), "/"), "/") {
			at = filepath.Join(at, part)
			if at == filepath.Dir(e.Home) && p != at {
				continue // the folder of home folders says nothing by itself
			}
			f.Trail = append(f.Trail, Crumb{at, e.callFolder(at)})
		}
	}
	for i := range f.Entries {
		f.Entries[i].Known = true
		if o, _ := w.Whose(f.Entries[i].Path); o != nil {
			f.Entries[i].Owner = o
		}
	}
	return f, nil
}

func (e *Env) callFolder(p string) string {
	switch p {
	case e.Home:
		return "Home"
	case e.trash():
		return "Trash"
	case e.Lib("Mobile Documents"):
		return "iCloud Drive"
	}
	return filepath.Base(p)
}
