package core

import (
	"debug/macho"
	"encoding/binary"
	"io"
	"os"
	"strings"

	"howett.net/plist"
)

// Binary is what an executable reveals about its app: the processors it runs
// on, and the app groups its signature declares. It is read straight from the
// file, which is far quicker than launching codesign for every app.
type Binary struct {
	Archs  []string
	Groups []string
	Clouds []string // iCloud containers
}

const (
	lcCodeSignature   = 0x1d
	magicSuperBlob    = 0xfade0cc0
	magicEntitlements = 0xfade7171
	maxSignature      = 64 << 20
)

func ReadBinary(path string) (Binary, error) {
	var b Binary
	f, err := os.Open(path)
	if err != nil {
		return b, err
	}
	defer f.Close()

	if fat, err := macho.NewFatFile(f); err == nil {
		for _, a := range fat.Arches {
			b.Archs = append(b.Archs, archName(a.Cpu))
			b.readSignature(f, int64(a.Offset), a.File)
		}
		return b, nil
	}
	m, err := macho.NewFile(f)
	if err != nil {
		return b, err
	}
	b.Archs = []string{archName(m.Cpu)}
	b.readSignature(f, 0, m)
	return b, nil
}

func archName(c macho.Cpu) string {
	switch c {
	case macho.CpuArm64:
		return "arm64"
	case macho.CpuAmd64:
		return "x86_64"
	case macho.Cpu386:
		return "i386"
	}
	return strings.ToLower(c.String())
}

func (b *Binary) readSignature(r io.ReaderAt, base int64, m *macho.File) {
	if b.Groups != nil {
		return
	}
	for _, l := range m.Loads {
		raw := l.Raw()
		if len(raw) < 16 || m.ByteOrder.Uint32(raw) != lcCodeSignature {
			continue
		}
		off, size := m.ByteOrder.Uint32(raw[8:]), m.ByteOrder.Uint32(raw[12:])
		if size < 12 || size > maxSignature {
			return
		}
		sig := make([]byte, size)
		if _, err := r.ReadAt(sig, base+int64(off)); err != nil && err != io.EOF {
			return
		}
		b.parseSuperBlob(sig)
		return
	}
}

func (b *Binary) parseSuperBlob(sig []byte) {
	be := binary.BigEndian
	if len(sig) < 12 || be.Uint32(sig) != magicSuperBlob {
		return
	}
	count := int(be.Uint32(sig[8:]))
	for i := 0; i < count && 12+i*8+8 <= len(sig); i++ {
		off := int64(be.Uint32(sig[12+i*8+4:]))
		if off+8 > int64(len(sig)) {
			continue
		}
		size := int64(be.Uint32(sig[off+4:]))
		if size < 8 || off+size > int64(len(sig)) {
			continue
		}
		blob := sig[off : off+size]
		if be.Uint32(blob) != magicEntitlements {
			continue
		}
		var ent struct {
			Groups   any `plist:"com.apple.security.application-groups"`
			Clouds   any `plist:"com.apple.developer.icloud-container-identifiers"`
			Ubiquity any `plist:"com.apple.developer.ubiquity-container-identifiers"`
		}
		if _, err := plist.Unmarshal(blob[8:], &ent); err == nil {
			b.Groups = stringList(ent.Groups)
			b.Clouds = append(stringList(ent.Clouds), stringList(ent.Ubiquity)...)
		}
	}
}

func stringList(v any) []string {
	out := []string{}
	switch t := v.(type) {
	case string:
		out = append(out, t)
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}
