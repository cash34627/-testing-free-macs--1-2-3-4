package core

import "strings"

// Mac describes the computer.
type Mac struct {
	OS   string `json:"os"`   // such as "macOS 26.2"
	Chip string `json:"chip"` // such as "Apple M4"
}

// Mac asks once; neither answer changes while Extirpate is open.
func (e *Env) Mac() Mac {
	e.macOnce.Do(func() {
		e.mac.OS = "macOS"
		if out, err := e.Run("/usr/bin/sw_vers", "-productVersion"); err == nil {
			e.mac.OS = strings.TrimSpace("macOS " + strings.TrimSpace(string(out)))
		}
		if out, err := e.Run("/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string"); err == nil {
			e.mac.Chip = strings.TrimSpace(string(out))
		}
	})
	return e.mac
}
