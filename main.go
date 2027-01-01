// Extirpate removes macOS apps together with the files they leave behind.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"extirpate/internal/core"
	"extirpate/internal/server"
	"extirpate/internal/window"
)

func init() { runtime.LockOSThread() } // AppKit insists on the main thread

func main() {
	args := os.Args[1:]
	if len(args) == 2 && strings.HasPrefix(args[0], "__") {
		exitOn(helper(args[0], args[1]))
		return
	}
	if os.Getuid() == 0 && runtime.GOOS == "darwin" {
		exitOn(errors.New("run this as yourself, not with sudo; it asks for a password when it needs one"))
	}
	env := core.NewEnv()
	if len(args) > 0 {
		exitOn(command(env, args))
		return
	}
	exitOn(interactive(env))
}

// helper runs one small job in a process of its own: as administrator, or
// through macOS frameworks whose failure must not take the app along.
func helper(job, arg string) error {
	switch job {
	case "__root":
		return core.RunRootHelper(arg)
	case "__quit":
		pid, err := strconv.Atoi(arg)
		if err != nil {
			return err
		}
		return core.PoliteQuit(pid)
	case "__icon":
		png, err := core.NativeIcon(arg)
		if err == nil {
			_, err = os.Stdout.Write(png)
		}
		return err
	case "__trash":
		to, err := core.TrashItem(arg)
		if err == nil {
			fmt.Println(to)
		}
		return err
	case "__available":
		n, err := core.Available(arg)
		if err == nil {
			fmt.Println(n)
		}
		return err
	case "__access":
		fmt.Println(core.NewEnv().Access())
		return nil
	case "__original":
		path, err := core.OriginalPath(arg)
		fmt.Println(path)
		return err
	}
	return errors.New("unknown job")
}

func exitOn(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "extirpate:", err)
		os.Exit(1)
	}
}

func interactive(env *core.Env) error {
	s := server.New(env)
	addr, err := s.Start()
	if err != nil {
		return err
	}
	// The marker is cleared once the window has loaded. Finding a fresh one
	// means the last attempt crashed, so use the default browser for a day.
	marker := env.Lib("Application Support", core.AppName, "window-starting")
	if st, err := os.Stat(marker); err != nil || time.Since(st.ModTime()) > 24*time.Hour {
		os.MkdirAll(filepath.Dir(marker), 0o700)
		os.WriteFile(marker, nil, 0o600)
		s.Quit = window.Quit
		s.OnReady = func() { os.Remove(marker) }
		if err := window.Run(window.Options{Title: core.AppName, Busy: s.Busy, Open: s.Opened,
			Address: func(look string) string { return addr + "&" + look }}); err == nil {
			return nil
		}
	}
	s.Quit = func() { os.Exit(0) }
	if _, err := env.Run("/usr/bin/open", addr); err != nil {
		fmt.Println("Open this address in a browser:", addr)
	}
	for s.Busy() || s.Idle() < 5*time.Minute {
		time.Sleep(5 * time.Second)
	}
	return nil
}

const usage = `Usage: extirpate [command]

  list                 installed apps
  sizes                scan everything and show how much each app really takes up
  disk                 what takes up space on this Mac, macOS itself included
  scan <app>           show what removing an app would take with it
  remove <app>         move an app and its files to the Trash (asks first)
                       both also take software that has no app, by its name
  removed              apps that were removed
  check <id>           look again for anything a removal left behind
  search <name>        look for an app that was deleted some other way
  leftovers            files of apps that are already gone
  uninstall-extirpate  remove Extirpate itself and everything it stored

Without a command, opens the app.`

func command(env *core.Env, args []string) error {
	arg := strings.Join(args[1:], " ")
	switch args[0] {
	case "list":
		for _, a := range env.Apps() {
			fmt.Printf("%-34s %-14s %-14s %s\n", a.Name, a.Version, strings.Join(a.Archs, "+"), a.BundleID)
		}
	case "sizes":
		w, err := world(env)
		if err != nil {
			return err
		}
		var all []*core.Footprint
		names := map[string]string{}
		for _, a := range w.Catalog.All() {
			if f := w.Known[a.Path]; f != nil {
				all, names[f.Path] = append(all, f), a.Name
			}
		}
		sort.Slice(all, func(i, j int) bool { return all[i].Total() > all[j].Total() })
		for _, f := range all {
			fmt.Printf("%9s  %-34s app %s, files %s\n", bytes(f.Total()), names[f.Path], bytes(f.App), bytes(f.Files))
		}
		fmt.Println("\nWithout an app:")
		for _, l := range w.Loose {
			fmt.Printf("%9s  %s\n", bytes(l.Footprint().Files), l.Name)
			for _, x := range l.Parts {
				fmt.Printf("           %s\n", x.Path)
			}
		}
	case "disk":
		m, err := env.Measure(context.Background(), nil)
		if err != nil {
			return err
		}
		v := m.Complete(env.Volume())
		f, err := m.Whole(v)
		if err != nil {
			return err
		}
		fmt.Printf("%9s  %s used of %s\n", bytes(v.Total-v.Free-v.Spare), v.OS, bytes(v.Total))
		for _, en := range f.Entries {
			fmt.Printf("%9s  %s\n", bytes(en.Size), en.Name)
		}
		fmt.Printf("%9s  smaller things\n%9s  cleared when needed\n%9s  free\n", bytes(f.Rest), bytes(v.Spare), bytes(v.Free))
	case "scan", "remove":
		c := env.Catalog()
		var app *core.App
		for _, a := range c.Apps {
			if strings.EqualFold(a.Name, strings.TrimSuffix(arg, ".app")) || strings.EqualFold(a.BundleID, arg) || a.Path == arg {
				app = a
			}
		}
		var scan *core.Report
		var err error
		if app != nil {
			scan, err = env.Scan(context.Background(), c, app, narrate)
		} else {
			// Software without an app is known once every app was scanned.
			list := env.Ledger().Strays()
			if len(list) == 0 {
				w, err := world(env)
				if err != nil {
					return err
				}
				list = w.Loose
			}
			i := slices.IndexFunc(list, func(l *core.Loose) bool { return strings.EqualFold(l.Name, arg) })
			if i < 0 {
				return fmt.Errorf("nothing here is called %q", arg)
			}
			scan, err = env.ScanLoose(context.Background(), c, list[i], narrate)
		}
		if err != nil {
			return err
		}
		req := show(scan)
		if args[0] == "scan" {
			return nil
		}
		return remove(env, req)
	case "check":
		scan, err := env.Recheck(context.Background(), arg, narrate)
		if err != nil {
			return err
		}
		if len(scan.Findings) == 0 {
			fmt.Println("Nothing is left.")
			return nil
		}
		return remove(env, show(scan))
	case "search":
		scan, err := env.Search(context.Background(), arg, narrate)
		if err != nil {
			return err
		}
		show(scan)
	case "leftovers":
		for _, o := range env.Orphans(env.Catalog()) {
			fmt.Printf("%s (%s)\n", o.ID, bytes(o.Size))
			for _, f := range o.Findings {
				fmt.Printf("  %s\n", f.Display)
			}
		}
	case "removed":
		for _, r := range env.Removed(env.Catalog()) {
			fmt.Printf("%s  %-30s %s in the Trash\n", r.ID, r.Profile.Name, bytes(r.Held()))
		}
	case "uninstall-extirpate":
		for _, p := range env.SelfParts() {
			fmt.Printf("%9s  %s\n", bytes(p.Size), p.What)
		}
		if !confirm("Remove Extirpate and all of this? This can't be undone.") {
			return nil
		}
		res, err := env.SelfUninstall()
		if err != nil {
			return err
		}
		if res.Stuck != "" {
			return errors.New("macOS kept the app, which is here: " + res.Stuck)
		}
		fmt.Println("Extirpate was uninstalled.")
	case "help", "-h", "--help":
		fmt.Println(usage)
	default:
		return errors.New("unknown command\n\n" + usage)
	}
	return nil
}

// world scans the whole Mac.
func world(env *core.Env) (*core.World, error) {
	ctx := context.Background()
	m, err := env.Measure(ctx, nil)
	if err != nil {
		return nil, err
	}
	c := env.Catalog()
	c.System = env.SystemApps()
	var mu sync.Mutex
	known, all := map[string]*core.Footprint{}, c.All()
	err = env.Survey(ctx, c, all, func(*core.App) {}, func(a *core.App, f *core.Footprint, _ *core.Report) {
		mu.Lock()
		known[a.Path] = f
		fmt.Fprintf(os.Stderr, "%d of %d\r", len(known), len(all))
		mu.Unlock()
	})
	if err != nil {
		return nil, err
	}
	w := &core.World{Env: env, Catalog: c, Known: known, Loose: env.Loose(c, known, env.Trashed(c), m.Size), Map: m, Volume: m.Complete(env.Volume())}
	w.Index()
	return w, nil
}

func narrate(p core.Progress) { fmt.Fprintf(os.Stderr, "%3.0f%% %s\n", p.Part*100, p.Text) }

// show prints a scan and prepares the removal of what is marked in it.
func show(r *core.Report) core.Request {
	req := core.Request{Name: r.Profile.Name, Profile: r.Profile}
	for _, f := range r.Findings {
		box := "[ ]"
		if f.Selected {
			box = "[x]"
			req.Findings = append(req.Findings, f)
		} else {
			req.Skipped = append(req.Skipped, f.Path)
		}
		fmt.Printf("%s %9s  %s\n               %s\n", box, bytes(f.Size), f.Display, strings.TrimSuffix(f.Reason+". "+f.Note, ". "))
	}
	for _, k := range r.Kept {
		fmt.Printf("Left alone: %s\n               %s\n", k.What, k.Why)
	}
	return req
}

func remove(env *core.Env, req core.Request) error {
	var total int64
	for _, f := range req.Findings {
		total += f.Size
	}
	if len(req.Findings) == 0 || !confirm(fmt.Sprintf("Move the %d marked items (%s) to the Trash?", len(req.Findings), bytes(total))) {
		return nil
	}
	r, left, err := env.Uninstall(context.Background(), req, narrate)
	if errors.Is(err, core.ErrStillRunning) {
		if !confirm(req.Name + " did not quit and may have unsaved work. Force it to quit?") {
			return nil
		}
		req.Force = true
		r, left, err = env.Uninstall(context.Background(), req, narrate)
	}
	if r != nil {
		report(r)
		gone, all := r.Gone()
		fmt.Printf("%d of %d items confirmed gone.\n", gone, all)
	}
	if left != nil && len(left.Findings) > 0 {
		fmt.Printf("Still there, for you to decide (extirpate check %s):\n", r.ID)
		show(left)
	}
	return err
}

func report(r *core.Record) {
	for _, it := range r.Items {
		fmt.Printf("%-9s %s", it.State, it.Display)
		if it.Error != "" {
			fmt.Printf("  (%s)", it.Error)
		}
		fmt.Println()
	}
	fmt.Println("Record:", r.ID)
}

func confirm(q string) bool {
	fmt.Print(q, " [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

func bytes(n int64) string {
	const k = 1000
	switch {
	case n >= k*k*k:
		return fmt.Sprintf("%.1f GB", float64(n)/(k*k*k))
	case n >= k*k:
		return fmt.Sprintf("%.1f MB", float64(n)/(k*k))
	}
	return fmt.Sprintf("%d KB", n/k)
}
