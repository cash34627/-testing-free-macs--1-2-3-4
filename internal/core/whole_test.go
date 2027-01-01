package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Every way of looking at the disk has to come to the same numbers.
func TestTheWholeDiskAddsUp(t *testing.T) {
	const MB = 1 << 20
	m := newMac(t)
	big := func(p string, mb int) {
		m.write(p, "")
		os.WriteFile(p, make([]byte, mb*MB), 0o644)
	}
	app := m.app("Relay", "com.acme.relay")
	big(app+"/Contents/big", 4)
	big(filepath.Join(m.Home, "Movies/clip.mov"), 30)
	big(m.Lib("Application Support/Relay/db"), 20)
	big(m.Lib("Caches/com.acme.relay/x"), 6)
	big(m.Lib("Developer/Xcode/DerivedData/x"), 7)
	big(m.P("/opt/homebrew/Cellar/x"), 5)
	big(m.P("/private/var/db/x"), 3)
	big(m.P("/Users/Shared/x"), 2)
	assets := "/System/Volumes/Data/System/Library/AssetsV2/com_apple_MobileAsset_"
	big(m.P(assets+"iOSSimulatorRuntime/x.asset/a"), 9)
	big(m.P(assets+"UAF_Siri_Understanding/x.asset/a"), 4)
	big(m.P(assets+"Font7/x.asset/a"), 3)
	d, err := m.Measure(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, spare := range []int64{0, 10 * MB, 1000 * MB} {
		v := Volume{Free: 100 * MB, System: 50 * MB, OS: "macOS 26.2", Spare: spare, Parts: map[string]int64{"System": 40 * MB, "VM": 10 * MB}}
		v.Total = v.Free + v.System + d.Root.Size + 41*MB // 16 of which are downloads of macOS
		v = d.Complete(v)
		if v.Parts["Simulators"]>>20 != 9 || v.Parts["Intelligence"]>>20 != 4 || v.Parts["Downloads"]>>20 != 3 || v.Parts["VM"] != 10*MB {
			t.Errorf("parts of macOS: %v", v.Parts)
		}
		if want := min(spare, 41*MB-(v.System-50*MB)); v.Spare != want {
			t.Errorf("spare is %d, want %d", v.Spare, want)
		}
		used := v.Total - v.Free - v.Spare
		var sum int64
		shares := d.Shares(v)
		for _, n := range shares {
			sum += n
		}
		if sum != used {
			t.Errorf("the kinds make %d of %d", sum, used)
		}
		whole, err := d.Whole(v)
		if err != nil || used-whole.Size > smallest || whole.Size > used {
			t.Errorf("the start page has %d of %d (%v)", whole.Size, used, err)
		}
		listed := whole.Rest
		names := map[string]Entry{}
		for _, en := range whole.Entries {
			listed += en.Size
			names[en.Name] = en
		}
		if listed != whole.Size {
			t.Errorf("entries make %d of %d", listed, whole.Size)
		}
		if en := names["macOS 26.2"]; en.Size != v.System || en.Why == "" || len(en.Kids) != 5 {
			t.Errorf("macOS: %+v", en)
		}
		if home := names[filepath.Base(m.Home)]; home.Path != m.Home || home.Kind != KindMedia || names["Users"].Path != "" {
			t.Errorf("home: %+v", home)
		}
		if spare == 0 && ((25*MB-names["System data"].Size)>>20 != 0 || names["System data"].Why == "") {
			t.Errorf("system data: %+v", names["System data"])
		}
		for kind, n := range shares {
			f := d.Largest(kind, v, 200)
			got := f.Rest
			for _, en := range f.Entries {
				got += en.Size
				if en.Kind != kind {
					t.Errorf("%s among %s", en.Path, kind)
				}
			}
			if got != n || f.Size != n || f.Rest < 0 || f.Rest > 3*MB {
				t.Errorf("%s: listed %d with %d left of %d", kind, got, f.Rest, n)
			}
		}
	}
	for _, p := range []string{PlaceSystem, PlaceHidden, PlaceSystem + "VM", m.P("/private/var"), m.Home, m.P("/Users"), m.P("/opt/homebrew")} {
		if m.Removable(p) == nil {
			t.Errorf("%s can be removed", p)
		}
	}
}
