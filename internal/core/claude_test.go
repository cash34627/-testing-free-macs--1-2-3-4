package core

import (
	"context"
	"strings"
	"testing"
)

// Claude keeps a second app, also called Claude, inside its own data folder.
// That must not put the folder in doubt: it holds most of what Claude uses.
func TestAnAppInsideItsOwnData(t *testing.T) {
	m := newMac(t)
	app := m.app("Claude", "com.anthropic.claudefordesktop")
	data := m.Lib("Application Support/Claude")
	m.write(data+"/vm_bundles/rootfs.img", strings.Repeat("x", 3<<20))
	inner := data + "/claude-code/2.1.0/claude.app"
	m.write(inner+"/Contents/Info.plist", dict("CFBundleIdentifier", "com.anthropic.claude-code", "CFBundleName", "Claude"))
	m.mdfind = inner + "\n"
	c := m.Catalog()
	if len(c.Others) != 1 {
		t.Fatal("the inner app was not found")
	}
	r, err := m.Scan(context.Background(), c, c.Apps[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	want(t, m.scan("Claude"), "~/Library/Application Support/Claude", Likely)
	if f := Sum(c.Apps[0], r); f.Files < 3<<20 {
		t.Errorf("%s: counts only %d", app, f.Files)
	}
}
