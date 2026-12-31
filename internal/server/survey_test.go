package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"extirpate/internal/core"
)

func pretend(t *testing.T, n int) (*core.Env, func(string) string) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	e := core.NewEnv()
	e.Root, e.Home = root, filepath.Join(root, "Users/sam")
	e.Run = func(string, ...string) ([]byte, error) { return nil, errors.New("unavailable") }
	write := func(p string) string {
		p = filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, make([]byte, 50<<10), 0o644)
		return p
	}
	for i := range n {
		p := write(fmt.Sprintf("Applications/App%02d.app/Contents/Info.plist", i))
		os.WriteFile(p, []byte(fmt.Sprintf(`<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.maker%02d.thing</string></dict></plist>`, i)), 0o644)
		write(fmt.Sprintf("Users/sam/Library/Containers/com.maker%02d.thing/Data/x", i))
	}
	return e, write
}

func settled(t *testing.T, s *Server) surveyAnswer {
	t.Helper()
	for range 2000 {
		if v := s.surveyState(); !v.Running {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the survey does not end")
	return surveyAnswer{}
}

func TestSurveyRunsPausesAndIsRemembered(t *testing.T) {
	e, write := pretend(t, 12)
	var mu sync.Mutex
	refuse, delay := true, 10*time.Millisecond
	write("Users/sam/Library/Safari/x")
	e.ReadDir = func(p string) ([]os.DirEntry, error) {
		mu.Lock()
		defer mu.Unlock()
		if refuse && p == e.Home+"/Library/Safari" {
			return nil, syscall.EPERM
		}
		return os.ReadDir(p)
	}
	e.Run = func(name string, args ...string) ([]byte, error) {
		mu.Lock()
		d := delay
		mu.Unlock()
		time.Sleep(d)
		return nil, errors.New("unavailable")
	}
	s := New(e)
	s.survey(false)
	s.survey(false) // a second one must not start alongside
	for s.surveyState().Done < 2 {
		time.Sleep(time.Millisecond)
	}
	if !s.stopSurvey() || s.stopSurvey() {
		t.Error("cannot be stopped once")
	}
	v := s.surveyState()
	if v.Running || v.Finished != nil || len(v.Sizes) == 0 || len(v.Sizes) >= 12 {
		t.Fatalf("after a stop: %+v", v)
	}
	s.survey(false)
	if v = settled(t, s); v.Finished == nil || v.Done != 12 || len(v.Sizes) != 12 || !v.Partial {
		t.Fatalf("after the end: %+v", v)
	}
	for p, f := range v.Sizes {
		if f.Files < 50<<10 {
			t.Errorf("%s: %+v", p, f)
		}
	}

	// The next launch knows everything already, and only looks at what is new.
	mu.Lock()
	delay = 0
	mu.Unlock()
	next := New(e) // while macOS still refuses
	if v := next.surveyState(); len(v.Sizes) != 12 || v.Finished == nil {
		t.Fatalf("forgot: %+v", v)
	}
	os.WriteFile(write("Applications/New.app/Contents/Info.plist"), []byte(`<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.new.thing</string></dict></plist>`), 0o644)
	was := next.ledger.All()
	next.survey(false)
	v = settled(t, next)
	if len(v.Sizes) != 13 {
		t.Errorf("%d apps", len(v.Sizes))
	}
	for p, f := range was {
		if !v.Sizes[p].When.Equal(f.When) {
			t.Errorf("scanned %s for nothing", p)
		}
	}
	// Once macOS stops hiding files, everything is measured again.
	mu.Lock()
	refuse = false
	mu.Unlock()
	next.survey(false)
	v = settled(t, next)
	for p, f := range was {
		if !v.Sizes[p].When.After(f.When) {
			t.Errorf("kept the old size of %s", p)
		}
	}
	if v.Partial {
		t.Error("still says that something is hidden")
	}
}

// A removal during the survey must win, and the survey carry on after it.
func TestRemovalInterruptsTheSurvey(t *testing.T) {
	e, _ := pretend(t, 15)
	s := New(e)
	app := filepath.Join(e.Root, "Applications/App03.app")
	c := s.load()
	s.survey(true)
	_, a, err := s.find(app)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := e.Scan(t.Context(), c, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.exclusively(func() (*core.Record, error) {
		if s.surveyState().Running {
			t.Error("still scanning while removing")
		}
		r, _, err := e.Uninstall(t.Context(), core.Request{Name: a.Name, Profile: rep.Profile, Findings: rep.Findings}, nil)
		return r, err
	}); err != nil {
		t.Fatal(err)
	}
	s.survey(false)
	v := settled(t, s)
	if len(v.Sizes) != 14 || v.Sizes[app] != nil || v.Finished == nil {
		t.Errorf("%d apps, %v", len(v.Sizes), v.Sizes[app])
	}
	if s.recent(a) != nil {
		t.Error("would show the scan of an app that is gone")
	}
	if _, _, err := s.find(app); err == nil {
		t.Error("still offers it")
	}
	if got, _ := s.removed(nil); !strings.Contains(fmt.Sprint(got), "App03") {
		t.Errorf("removed: %v", got)
	}
}

func TestSystemAppsAreNeverOffered(t *testing.T) {
	e, write := pretend(t, 1)
	info := write("System/Applications/Mail.app/Contents/Info.plist")
	os.WriteFile(info, []byte(`<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.apple.mail</string></dict></plist>`), 0o644)
	s := New(e)
	c := s.load()
	if len(c.All()) != 2 {
		t.Fatalf("%d apps", len(c.All()))
	}
	mail := filepath.Join(e.Root, "System/Applications/Mail.app")
	if _, _, err := s.find(mail); err == nil {
		t.Error("offers to remove Mail")
	}
	s.survey(false)
	settled(t, s)
	if s.reports[mail] != nil {
		t.Error("keeps a list of Mail's files")
	}
}

// What is removed while the disk is being measured must not stay on the map.
func TestMeasuringDuringARemoval(t *testing.T) {
	e, write := pretend(t, 1)
	film := write("Users/sam/Movies/film.mov")
	os.WriteFile(film, make([]byte, 3<<20), 0o644)
	s := New(e)
	var once sync.Once
	e.ReadDir = func(p string) ([]os.DirEntry, error) {
		es, err := os.ReadDir(p)
		if strings.HasSuffix(p, "/Movies") {
			once.Do(func() { // after it was listed
				s.exclusively(func() (*core.Record, error) {
					return e.Remove(core.Request{Name: "film", Files: true, Findings: []core.Finding{{Path: film, Category: core.CatOther}}})
				})
			})
		}
		return es, err
	}
	req, _ := http.NewRequest("POST", "/", strings.NewReader("{}"))
	if _, err := s.measure(req); err != nil {
		t.Fatal(err)
	}
	if s.disk.Has(film) || !s.disk.Has(e.Home+"/.Trash/film.mov") {
		t.Error("the map is out of date")
	}
}
