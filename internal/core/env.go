// Package core finds and removes macOS applications together with
// the files they leave elsewhere on disk.
package core

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	AppName  = "Extirpate"
	BundleID = "app.extirpate.Extirpate"
	Version  = "6.0.0"
)

// Env is everything the engine knows about the machine. Root is "/" in
// production and a temporary directory in tests.
type Env struct {
	Root string
	Home string
	UID  int
	Exe  string

	// Run executes a system tool and returns its standard output.
	Run func(name string, args ...string) ([]byte, error)
	// ReadDir lists a folder.
	ReadDir func(dir string) ([]os.DirEntry, error)
	// Writable reports whether the current user may write to a path.
	Writable func(path string) bool
	// Quit politely asks a process to exit; it reports false if the process
	// is not a regular app and has to be signalled instead.
	Quit func(pid int) bool
	// Program returns the file that a process runs.
	Program func(pid int) string
	// Kill sends a signal.
	Kill func(pid int, sig syscall.Signal) error
	// Elevate runs a plan as administrator.
	Elevate func(p RootPlan) (RootResult, error)
	// Trash asks macOS to move something to the Trash, which also lets Finder
	// put it back. It returns the new place. Without it, files are renamed.
	Trash   func(path string) (string, error)
	macOnce sync.Once
	mac     Mac

	// Space gives the size of a disk and what is free on it.
	Space func(path string) (total, free int64)
	// Detach starts a process that outlives this one.
	Detach func(cmd *exec.Cmd) error

	seenMu sync.Mutex
	seen   []string // apps that measuring the disk came across

	tempOnce sync.Once
	temps    []string
}

func NewEnv() *Env {
	home, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	e := &Env{Root: "/", Home: filepath.Clean(home), UID: os.Getuid(), Exe: exe, ReadDir: os.ReadDir}
	e.Run = func(name string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), limit(name))
		defer cancel()
		return exec.CommandContext(ctx, name, args...).Output()
	}
	e.Writable = func(p string) bool { return syscall.Access(p, 2) == nil }
	// AppKit is only used in a process of its own, so that a fault there
	// cannot stop a removal half-way.
	e.Quit = func(pid int) bool {
		_, err := e.Run(e.Exe, "__quit", itoa(pid))
		return err == nil
	}
	if runtime.GOOS == "darwin" {
		e.Trash = func(p string) (string, error) {
			out, err := e.Run(e.Exe, "__trash", p)
			return strings.TrimSuffix(string(out), "\n"), err
		}
	}
	e.Detach = func(cmd *exec.Cmd) error { return cmd.Start() }
	e.Kill = syscall.Kill
	e.Program = programOf
	e.Space = func(p string) (int64, int64) {
		var st syscall.Statfs_t
		if syscall.Statfs(p, &st) != nil {
			return 0, 0
		}
		return int64(st.Blocks) * int64(st.Bsize), int64(st.Bavail) * int64(st.Bsize)
	}
	e.Elevate = e.elevateWithPassword
	return e
}

// limit is how long a system tool may take. Scripts may be waiting for the
// person to answer a question.
func limit(tool string) time.Duration {
	if tool == "/usr/bin/osascript" {
		return 5 * time.Minute
	}
	return 45 * time.Second
}

// sawApps remembers apps in places of the person's own.
func (e *Env) sawApps(paths []string) {
	var keep []string
	for _, p := range paths {
		if e.isStrayCopy(p) {
			keep = append(keep, p)
		}
	}
	e.seenMu.Lock()
	e.seen = keep
	e.seenMu.Unlock()
}

func (e *Env) seenApps() []string {
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	return append([]string{}, e.seen...)
}

// P maps an absolute macOS path onto the environment's root.
func (e *Env) P(abs string) string { return filepath.Join(e.Root, abs) }

// Lib returns a path inside the user's Library.
func (e *Env) Lib(parts ...string) string {
	return filepath.Join(append([]string{e.Home, "Library"}, parts...)...)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func itoa(n int) string { return strconv.Itoa(n) }

func isDir(p string) bool { st, err := os.Lstat(p); return err == nil && st.IsDir() }

// inside reports whether p is strictly beneath dir.
func inside(p, dir string) bool {
	return strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// needsAdmin reports whether moving p elsewhere requires administrator rights.
// Moving a directory rewrites its ".." entry, so the directory itself must be
// writable as well as its parent.
func (e *Env) needsAdmin(p string) bool {
	if !e.Writable(filepath.Dir(p)) {
		return true
	}
	return isDir(p) && !e.Writable(p)
}

// DiskUsage returns the space allocated to p, counting hard links once.
func DiskUsage(p string) int64 {
	type inode struct{ dev, ino uint64 }
	seen := map[inode]bool{}
	var total int64
	filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if d.IsDir() && dataless(info) {
			return fs.SkipDir // in iCloud only; looking inside would download it
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			total += info.Size()
			return nil
		}
		if st.Nlink > 1 && !d.IsDir() {
			k := inode{uint64(st.Dev), uint64(st.Ino)}
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		total += int64(st.Blocks) * 512
		return nil
	})
	return total
}

// parallel runs fn for 0..n-1 on a bounded number of goroutines.
func parallel(n, workers int, fn func(i int)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			fn(i)
		}()
	}
	wg.Wait()
}
