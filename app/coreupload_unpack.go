package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// coreupload_unpack.go — what an uploaded core goes through before it is placed: the archive is
// unpacked with every entry checked (nothing outside the destination, no devices, a size and an
// entry budget), the files are laid out as a collected core's are (coreDir/<core>,
// coreDir/<core>.beside/, libDir/<the crashed host's paths>), the option files beside it are
// masked as the collector masks them, and the core is checked against the binary and the
// libraries that came with it: an ELF core, complete, which build of the binary it was written
// by, which libraries it maps that are not there.
//
// Nothing here logs or returns the content of a file: errors name entries and sizes only.

// coreUnpackBudget is what an upload may still write when unpacked: bytes and entries. One
// budget covers every archive and file of one upload.
type coreUnpackBudget struct {
	Bytes   int64
	Entries int
}

var errCoreBudget = errors.New("budget")

func (b *coreUnpackBudget) take(n int64) error {
	if n > b.Bytes {
		return fmt.Errorf("%w: unpacked, the upload is larger than the limit (CORE_UPLOAD_MAX_UNPACKED)", errCoreBudget)
	}
	b.Bytes -= n
	return nil
}

// coreDecompress returns a reader of r's content, gunzipped or un-zstd'ed when its first bytes
// say it is compressed (the name of an upload is not trusted to say so). xz and lz4 are refused
// with what to do instead.
func coreDecompress(r io.Reader) (io.Reader, func(), error) {
	br := bufio.NewReaderSize(r, 1<<20)
	head, _ := br.Peek(6)
	switch {
	case bytes.HasPrefix(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		d, err := zstd.NewReader(br, zstd.WithDecoderConcurrency(2), zstd.WithDecoderMaxWindow(1<<30))
		if err != nil {
			return nil, func() {}, fmt.Errorf("zstd: %w", err)
		}
		return d, d.Close, nil
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		g, err := gzip.NewReader(br)
		if err != nil {
			return nil, func() {}, fmt.Errorf("gzip: %w", err)
		}
		return g, func() { g.Close() }, nil
	case bytes.HasPrefix(head, []byte{0xfd, '7', 'z', 'X', 'Z', 0}):
		return nil, func() {}, fmt.Errorf("xz-compressed: decompress it (xz -d) or recompress with zstd or gzip")
	case bytes.HasPrefix(head, []byte{0x04, 0x22, 0x4d, 0x18}):
		return nil, func() {}, fmt.Errorf("lz4-compressed: decompress it (lz4 -d) or recompress with zstd or gzip")
	}
	return br, func() {}, nil
}

// coreArchivePath checks one archive entry name and returns it relative to the destination.
// An absolute name, a ".." anywhere, or a name that is empty after cleaning is refused: an
// upload is somebody else's file, and a tar can name any path.
func coreArchivePath(name string) (string, error) {
	n := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(n, "/") {
		return "", fmt.Errorf("the archive names an absolute path (%q): refused", coreQuoteName(name))
	}
	for _, el := range strings.Split(n, "/") {
		if el == ".." {
			return "", fmt.Errorf("the archive has an entry outside itself (%q): refused", coreQuoteName(name))
		}
	}
	c := path.Clean(n)
	if c == "." || c == "" {
		return "", nil
	}
	if strings.ContainsRune(c, 0) {
		return "", fmt.Errorf("the archive has an entry with a NUL in its name: refused")
	}
	return c, nil
}

// coreQuoteName shortens an entry name for a message.
func coreQuoteName(s string) string {
	if len(s) > 120 {
		return s[:117] + "..."
	}
	return s
}

// coreUnpackTar extracts a tar stream (already decompressed) into dst. Regular files and
// directories are written with plain modes (no set-id bits, owner-only nothing); hard links
// are linked to an entry already extracted; symbolic links are made after everything else,
// relative, and only when their target is inside dst (an absolute target is read as inside the
// archive, as gdb's sysroot reads it). Devices, FIFOs and sockets are skipped.
func coreUnpackTar(r io.Reader, dst string, b *coreUnpackBudget) (skipped int, err error) {
	tr := tar.NewReader(r)
	type link struct{ name, target string }
	var links []link
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return skipped, fmt.Errorf("read the archive: %w", err)
		}
		rel, err := coreArchivePath(h.Name)
		if err != nil {
			return skipped, err
		}
		if rel == "" {
			continue
		}
		if b.Entries--; b.Entries < 0 {
			return skipped, fmt.Errorf("%w: the archive has more entries than an upload may (%d)", errCoreBudget, coreUploadMaxEntries)
		}
		full := filepath.Join(dst, filepath.FromSlash(rel))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := coreMkdirIn(dst, full); err != nil {
				return skipped, err
			}
		case tar.TypeReg, tar.TypeRegA, tar.TypeGNUSparse:
			if err := b.take(h.Size); err != nil {
				return skipped, err
			}
			if err := coreMkdirIn(dst, filepath.Dir(full)); err != nil {
				return skipped, err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			if err := coreWriteFile(full, tr, mode, h.Size); err != nil {
				return skipped, fmt.Errorf("unpack %s: %w", coreQuoteName(rel), err)
			}
		case tar.TypeLink:
			t, err := coreArchivePath(h.Linkname)
			if err != nil || t == "" {
				return skipped, fmt.Errorf("the archive has a hard link outside itself (%q): refused", coreQuoteName(h.Name))
			}
			if err := coreMkdirIn(dst, filepath.Dir(full)); err != nil {
				return skipped, err
			}
			src := filepath.Join(dst, filepath.FromSlash(t))
			if fi, err := os.Lstat(src); err != nil || !fi.Mode().IsRegular() {
				return skipped, fmt.Errorf("the archive links %s to %s, which it does not hold", coreQuoteName(rel), coreQuoteName(t))
			}
			os.Remove(full)
			if err := os.Link(src, full); err != nil {
				return skipped, fmt.Errorf("unpack %s: %w", coreQuoteName(rel), err)
			}
		case tar.TypeSymlink:
			links = append(links, link{rel, h.Linkname})
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
		default:
			skipped++
		}
	}
	// Links last, so none can be used to write through while unpacking.
	for _, l := range links {
		target := strings.ReplaceAll(l.target, "\\", "/")
		var abs string
		if strings.HasPrefix(target, "/") {
			abs = path.Clean(strings.TrimLeft(target, "/"))
		} else {
			abs = path.Clean(path.Join(path.Dir(l.name), target))
		}
		if abs == ".." || strings.HasPrefix(abs, "../") || strings.ContainsRune(abs, 0) {
			return skipped, fmt.Errorf("the archive has a link pointing outside itself (%q): refused", coreQuoteName(l.name))
		}
		relTarget, err := filepath.Rel(filepath.Dir(filepath.FromSlash(l.name)), filepath.FromSlash(abs))
		if err != nil {
			skipped++
			continue
		}
		full := filepath.Join(dst, filepath.FromSlash(l.name))
		if err := coreMkdirIn(dst, filepath.Dir(full)); err != nil {
			return skipped, err
		}
		if _, err := os.Lstat(full); err == nil {
			skipped++ // a file or directory of that name came first
			continue
		}
		if err := os.Symlink(relTarget, full); err != nil {
			skipped++
		}
	}
	return skipped, nil
}

// coreMkdirIn makes dir (under root) and refuses when any existing part of it is a link: files
// are only ever written through real directories.
func coreMkdirIn(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refused: %s is outside the upload", filepath.Base(dir))
	}
	cur := root
	if rel == "." {
		return nil
	}
	for _, el := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, el)
		fi, err := os.Lstat(cur)
		switch {
		case err == nil && fi.IsDir():
		case err == nil:
			return fmt.Errorf("the archive has both a file and a directory named %s", el)
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
		default:
			return err
		}
	}
	return nil
}

// coreWriteFile writes exactly n bytes of r to name (replacing what is there). Long runs of
// zeros are left as holes, so a sparse core stays sparse on disk.
func coreWriteFile(name string, r io.Reader, mode os.FileMode, n int64) error {
	os.Remove(name)
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	w, err := coreCopySparse(f, io.LimitReader(r, n))
	if err == nil && w != n {
		err = fmt.Errorf("short entry: %d of %d bytes", w, n)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// coreCopySparse copies r to f, seeking over 64 KiB blocks of zeros, and sets f's length at
// the end so a trailing hole is kept.
func coreCopySparse(f *os.File, r io.Reader) (int64, error) {
	const blk = 64 << 10
	buf := make([]byte, blk)
	var off int64
	zero := make([]byte, blk)
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			if n == blk && bytes.Equal(buf, zero) {
				// a hole
			} else if _, werr := f.WriteAt(buf[:n], off); werr != nil {
				return off, werr
			}
			off += int64(n)
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return off, err
		}
	}
	return off, f.Truncate(off)
}

// ---------------------------------------------------------------- masking

// coreSecretLine is the collector's masking rule (dbcanvas-core-collect.sh, mask()): a
// KEY = VALUE, KEY: VALUE or KEY VALUE line (commented out or not) whose key names a secret.
var coreSecretLine = regexp.MustCompile(`(?i)^[ \t]*(?:[#;][ \t]*)?[-a-z0-9_.]*(?:pass|pwd|secret|token|auth|credential|conninfo|keyring|vault|ldap_bind|primaryauth|masterauth|requirepass)[-a-z0-9_.]*[ \t]*(?:=|:|[ \t])[ \t]*`)

// coreSecretArg is the same rule for a command line: --password=…, --ldap_bind_pw …
var coreSecretArg = regexp.MustCompile(`(?i)(--?[-a-z0-9_.]*(?:pass|pwd|secret|token|auth|credential|conninfo|keyring|vault|ldap_bind|primaryauth|masterauth|requirepass)[-a-z0-9_.]*[= ])("[^"]*"|'[^']*'|[^ \t]+)`)

const coreMaskedPrefix = "****(masked, "

// coreMaskLines masks each line as the collector does and says how many values it masked.
// A line the collector already masked is left as it is.
func coreMaskLines(in []byte) ([]byte, int) {
	var out bytes.Buffer
	n := 0
	lines := strings.SplitAfter(string(in), "\n")
	for _, ln := range lines {
		body := strings.TrimRight(ln, "\r\n")
		nl := ln[len(body):]
		if loc := coreSecretLine.FindStringIndex(body); loc != nil {
			v := body[loc[1]:]
			if v != "" && !strings.HasPrefix(v, coreMaskedPrefix) {
				out.WriteString(body[:loc[1]])
				fmt.Fprintf(&out, "%s%d chars)", coreMaskedPrefix, len([]rune(v)))
				out.WriteString(nl)
				n++
				continue
			}
		}
		out.WriteString(ln)
	}
	return out.Bytes(), n
}

// coreMaskArgs masks secret-looking options on a command line.
func coreMaskArgs(in []byte) ([]byte, int) {
	n := 0
	out := coreSecretArg.ReplaceAllStringFunc(string(in), func(m string) string {
		sm := coreSecretArg.FindStringSubmatch(m)
		if strings.HasPrefix(sm[2], coreMaskedPrefix) {
			return m
		}
		n++
		return sm[1] + fmt.Sprintf("%s%d chars)", coreMaskedPrefix, len([]rune(sm[2])))
	})
	return []byte(out), n
}

// coreMaskBeside masks the files beside a core that can hold secrets: every option file
// (options/…, and *.cnf, *.conf, *.ini, *.yaml, *.yml anywhere beside), and the process's command
// line and environment. It returns how many values were masked. Whatever the bundle says about
// its own masking (--raw), an upload is masked here.
func coreMaskBeside(dir string) (int, error) {
	total := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		base := strings.ToLower(path.Base(rel))
		var mask func([]byte) ([]byte, int)
		switch {
		case strings.HasPrefix(rel, "options/"), strings.HasSuffix(base, ".cnf"), strings.HasSuffix(base, ".conf"),
			strings.HasSuffix(base, ".ini"), strings.HasSuffix(base, ".yaml"), strings.HasSuffix(base, ".yml"):
			mask = coreMaskLines
		case base == "cmdline.txt", base == "environ.txt", base == "environ":
			mask = func(b []byte) ([]byte, int) {
				b2, n1 := coreMaskArgs(b)
				b3, n2 := coreMaskLines(bytes.ReplaceAll(b2, []byte{0}, []byte{'\n'}))
				return b3, n1 + n2
			}
		default:
			return nil
		}
		fi, err := d.Info()
		if err != nil || fi.Size() > 64<<20 {
			return err // an option file is small; a huge one is left for the size checks
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		m, n := mask(b)
		if n > 0 {
			if err := os.WriteFile(p, m, 0o644); err != nil {
				return err
			}
			total += n
		}
		return nil
	})
	return total, err
}

// ---------------------------------------------------------------- the check

// coreUploadCheck is what the check found: the page shows it as the upload's result.
type coreUploadCheck struct {
	Core         string   `json:"core"`
	Bytes        int64    `json:"bytes"`
	Arch         string   `json:"arch,omitempty"` // amd64 | arm64
	Truncated    bool     `json:"truncated"`
	MissingBytes int64    `json:"missingBytes,omitempty"`
	Exe          string   `json:"exe,omitempty"` // the executable the core names
	Signal       string   `json:"signal,omitempty"`
	Pid          int      `json:"pid,omitempty"`
	Threads      int      `json:"threads,omitempty"`
	Binary       string   `json:"binary,omitempty"` // where the binary is under the library directory
	BinaryBuild  string   `json:"binaryBuildId,omitempty"`
	CoreBuild    string   `json:"coreBuildId,omitempty"` // the executable's build id as the core holds it
	BuildIDMatch *bool    `json:"buildIdMatch,omitempty"`
	Libraries    int      `json:"libraries"` // mapped objects found in the library directory
	Objects      int      `json:"objects"`   // mapped objects the core names
	Missing      []string `json:"missing"`   // mapped objects not uploaded
	Mismatched   []string `json:"mismatched,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// coreIsELFCore says whether the file starts like an ELF core.
func coreIsELFCore(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	h := make([]byte, 18)
	if n, _ := io.ReadFull(f, h); n < 18 || string(h[:4]) != "\x7fELF" {
		return false
	}
	if h[5] == 2 {
		return binary.BigEndian.Uint16(h[16:]) == 4
	}
	return binary.LittleEndian.Uint16(h[16:]) == 4
}

// coreLibIndex finds a mapped file among the uploaded libraries: at its own path, at its
// /usr-merged twin (/lib64 ↔ /usr/lib64), at the path its directory resolves to, or by name
// anywhere (a flat ldd_files directory).
type coreLibIndex struct {
	root   string
	byName map[string][]string // base name → relative paths
}

func newCoreLibIndex(root string) *coreLibIndex {
	ix := &coreLibIndex{root: root, byName: map[string][]string{}}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		ix.byName[d.Name()] = append(ix.byName[d.Name()], filepath.ToSlash(rel))
		return nil
	})
	for _, v := range ix.byName {
		sort.Strings(v)
	}
	return ix
}

func (ix *coreLibIndex) find(p string) string {
	c := strings.TrimPrefix(path.Clean(p), "/")
	tries := []string{c}
	switch {
	case strings.HasPrefix(c, "usr/"):
		tries = append(tries, strings.TrimPrefix(c, "usr/"))
	default:
		tries = append(tries, "usr/"+c)
	}
	for _, t := range tries {
		if fi, err := os.Stat(filepath.Join(ix.root, filepath.FromSlash(t))); err == nil && fi.Mode().IsRegular() {
			return t
		}
	}
	for _, r := range ix.byName[path.Base(c)] {
		if fi, err := os.Stat(filepath.Join(ix.root, filepath.FromSlash(r))); err == nil && fi.Mode().IsRegular() {
			return r
		}
	}
	return ""
}

// coreFileBuildID is an ELF file's GNU build id, or "".
func coreFileBuildID(p string) string {
	f, err := elf.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	for _, pr := range f.Progs {
		if pr.Type != elf.PT_NOTE {
			continue
		}
		n := pr.Filesz
		if n > 1<<16 {
			n = 1 << 16
		}
		b := make([]byte, n)
		if _, err := pr.ReadAt(b, 0); err != nil && err != io.EOF {
			continue
		}
		if id := coreNoteBuildID(b, f.ByteOrder); id != "" {
			return id
		}
	}
	if s := f.Section(".note.gnu.build-id"); s != nil {
		if b, err := s.Data(); err == nil {
			return coreNoteBuildID(b, f.ByteOrder)
		}
	}
	return ""
}

// coreNoteBuildID finds NT_GNU_BUILD_ID in a block of notes.
func coreNoteBuildID(b []byte, bo binary.ByteOrder) string {
	for o := 0; o+12 <= len(b); {
		namesz, descsz, typ := int(bo.Uint32(b[o:])), int(bo.Uint32(b[o+4:])), bo.Uint32(b[o+8:])
		o += 12
		if namesz < 0 || descsz < 0 || o+namesz > len(b) {
			return ""
		}
		name := strings.TrimRight(string(b[o:o+namesz]), "\x00")
		o += (namesz + 3) &^ 3
		if o+descsz > len(b) {
			return ""
		}
		if name == "GNU" && typ == 3 {
			return hex.EncodeToString(b[o : o+descsz])
		}
		o += (descsz + 3) &^ 3
	}
	return ""
}

// coreMem reads a core's memory by virtual address (64-bit little-endian cores).
type coreMem struct {
	r     io.ReaderAt
	size  int64
	loads []corePhdr
}

func newCoreMem(r io.ReaderAt, size int64) (*coreMem, error) {
	eh := make([]byte, 64)
	if _, err := r.ReadAt(eh, 0); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	phoff, shoff := le.Uint64(eh[32:]), le.Uint64(eh[40:])
	phnum := int(le.Uint16(eh[56:]))
	if phnum == 0xffff {
		sh := make([]byte, 64)
		if _, err := r.ReadAt(sh, int64(shoff)); err != nil {
			return nil, err
		}
		phnum = int(le.Uint32(sh[44:]))
	}
	if phnum > 1<<22 {
		return nil, fmt.Errorf("too many segments")
	}
	pb := make([]byte, phnum*56)
	n, _ := r.ReadAt(pb, int64(phoff))
	m := &coreMem{r: r, size: size}
	for i := 0; i+56 <= n; i += 56 {
		p := corePhdr{Type: le.Uint32(pb[i:]), Off: le.Uint64(pb[i+8:]), Vaddr: le.Uint64(pb[i+16:]), Filesz: le.Uint64(pb[i+32:])}
		if p.Type == ptLOAD && p.Filesz > 0 {
			m.loads = append(m.loads, p)
		}
	}
	return m, nil
}

// read returns n bytes at vaddr, or nil when the core does not hold all of them.
func (m *coreMem) read(vaddr uint64, n int) []byte {
	for _, p := range m.loads {
		if vaddr >= p.Vaddr && vaddr+uint64(n) <= p.Vaddr+p.Filesz {
			off := int64(p.Off + (vaddr - p.Vaddr))
			if off+int64(n) > m.size {
				return nil
			}
			b := make([]byte, n)
			if _, err := m.r.ReadAt(b, off); err != nil {
				return nil
			}
			return b
		}
	}
	return nil
}

// buildIDAt reads the build id of the ELF object mapped at start, from the headers the kernel
// dumps (coredump_filter bit 4, on by default): its program headers, then its PT_NOTE.
func (m *coreMem) buildIDAt(start uint64) string {
	eh := m.read(start, 64)
	if eh == nil || string(eh[:4]) != "\x7fELF" || eh[4] != 2 || eh[5] != 1 {
		return ""
	}
	le := binary.LittleEndian
	phoff, phnum := le.Uint64(eh[32:]), int(le.Uint16(eh[56:]))
	if phnum == 0 || phnum > 128 {
		return ""
	}
	pb := m.read(start+phoff, phnum*56)
	if pb == nil {
		return ""
	}
	var base uint64
	found := false
	for i := 0; i < phnum; i++ {
		q := pb[i*56:]
		if le.Uint32(q) == ptLOAD && le.Uint64(q[8:]) == 0 {
			base, found = le.Uint64(q[16:])&^0xfff, true
			break
		}
	}
	if !found {
		return ""
	}
	bias := start - base
	for i := 0; i < phnum; i++ {
		q := pb[i*56:]
		if le.Uint32(q) != ptNOTE {
			continue
		}
		sz := int(le.Uint64(q[32:]))
		if sz <= 0 || sz > 4096 {
			continue
		}
		if b := m.read(bias+le.Uint64(q[16:]), sz); b != nil {
			if id := coreNoteBuildID(b, le); id != "" {
				return id
			}
		}
	}
	return ""
}

// checkUploadedCore checks a core against the library directory it came with.
func checkUploadedCore(corePath, libDir string) (*coreUploadCheck, *coreFacts, error) {
	f, err := os.Open(corePath)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	facts, err := parseCoreFacts(f, fi.Size())
	if err != nil {
		return nil, nil, fmt.Errorf("%s is not a core this page can read: %v", filepath.Base(corePath), err)
	}
	c := &coreUploadCheck{Core: filepath.Base(corePath), Bytes: fi.Size(), Arch: coreArchName(facts.Arch),
		Truncated: facts.Truncated, MissingBytes: facts.MissingBytes, Exe: facts.Exe, Pid: facts.Pid,
		Threads: facts.Threads, Missing: []string{}}
	if facts.Signal != nil && facts.Signal.No != 0 {
		c.Signal = facts.Signal.Name
		if c.Signal == "" {
			c.Signal = fmt.Sprintf("signal %d", facts.Signal.No)
		}
	}
	if c.Truncated {
		c.Warnings = append(c.Warnings, fmt.Sprintf("the core is truncated: %d bytes are missing from its end (systemd-coredump keeps 1-2 GiB by default; raise ProcessSizeMax and ExternalSizeMax, or use the collector's --take)", c.MissingBytes))
	}
	mem, _ := newCoreMem(f, fi.Size())
	ix := newCoreLibIndex(libDir)
	starts := map[string]uint64{}
	for _, e := range facts.files {
		if e.Off != 0 {
			continue
		}
		if s, ok := starts[e.Path]; !ok || e.Start < s {
			starts[e.Path] = e.Start
		}
	}
	for _, obj := range facts.ObjectList {
		rel := ix.find(obj)
		isExe := obj == facts.Exe
		if rel == "" {
			c.Missing = append(c.Missing, obj)
			continue
		}
		c.Libraries++
		var inCore string
		if s, ok := starts[obj]; ok && mem != nil {
			inCore = mem.buildIDAt(s)
		}
		have := coreFileBuildID(filepath.Join(libDir, filepath.FromSlash(rel)))
		if isExe {
			c.Binary, c.BinaryBuild, c.CoreBuild = rel, have, inCore
		}
		if inCore != "" && have != "" {
			match := inCore == have
			if isExe {
				c.BuildIDMatch = &match
			}
			if !match {
				c.Mismatched = append(c.Mismatched, fmt.Sprintf("%s: the core has build %s, the uploaded file is %s", obj, coreShortID(inCore), coreShortID(have)))
			}
		}
	}
	c.Objects = len(facts.ObjectList)
	if facts.Exe == "" || !strings.HasPrefix(facts.Exe, "/") {
		c.Warnings = append(c.Warnings, "the core does not name its executable's path (no NT_FILE note)")
	} else if c.Binary == "" {
		c.Warnings = append(c.Warnings, "the server binary "+facts.Exe+" was not uploaded: the analysis client installs the package's, and the version has to be exact")
	}
	if c.BuildIDMatch != nil && !*c.BuildIDMatch {
		c.Warnings = append(c.Warnings, "the uploaded binary is not the one that wrote this core (build ids differ): stacks and types would be wrong. Upload the binary from the crashed host")
	}
	if n := len(c.Missing); n > 0 {
		c.Warnings = append(c.Warnings, fmt.Sprintf("%d mapped librar%s not uploaded: frames inside %s show as addresses", n, map[bool]string{true: "y is", false: "ies are"}[n == 1], map[bool]string{true: "it", false: "them"}[n == 1]))
	}
	return c, facts, nil
}

func coreShortID(id string) string {
	if len(id) > 16 {
		return id[:16] + "…"
	}
	return id
}

// ---------------------------------------------------------------- what built it

// coreRPMName parses `rpm -qf` output: percona-server-server-8.0.43-34.1.el9.x86_64.
var coreRPMName = regexp.MustCompile(`^([A-Za-z0-9_.+-]+?)-(\d[A-Za-z0-9_.+~]*)-([A-Za-z0-9_.+~]+)\.(x86_64|aarch64|noarch|i686)$`)

var coreELDist = regexp.MustCompile(`\.el(\d+)`)

// coreBinaryVersion finds the server's version in the binary's read-only strings, for an upload
// without package information. The patterns are each engine's own version strings.
func coreBinaryVersion(binPath, engine string) string {
	f, err := elf.Open(binPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	var re *regexp.Regexp
	switch engine {
	case "mysql":
		re = regexp.MustCompile(`^((?:5\.7|8\.\d|9\.\d)\.\d+-\d+(?:\.\d+)?)$`)
	case "postgres":
		re = regexp.MustCompile(`^PostgreSQL (\d+\.\d+)\b`)
	case "mongodb":
		re = regexp.MustCompile(`^([4-9]\.\d+\.\d+-\d+)$`)
	case "valkey":
		re = regexp.MustCompile(`^([7-9]\.\d+\.\d+)$`)
	default:
		return ""
	}
	s := f.Section(".rodata")
	if s == nil {
		return ""
	}
	rd := bufio.NewReaderSize(s.Open(), 1<<20)
	for {
		str, err := rd.ReadString(0)
		if len(str) > 1 && len(str) < 200 {
			if m := re.FindStringSubmatch(strings.TrimRight(str, "\x00")); m != nil {
				return m[1]
			}
		}
		if err != nil {
			return ""
		}
	}
}

// coreOSOf maps os-release's ID and VERSION_ID to the OS and version an analysis client is
// deployed as.
func coreOSOf(id, ver string) (string, string) {
	id = strings.ToLower(strings.TrimSpace(id))
	ver = strings.TrimSpace(ver)
	major := ver
	if i := strings.Index(ver, "."); i > 0 {
		major = ver[:i]
	}
	switch id {
	case "ol", "oracle", "oraclelinux":
		return "oraclelinux", major
	case "rhel", "centos", "almalinux", "rocky":
		return "rocky", major
	case "ubuntu":
		return "ubuntu", ver
	case "debian":
		return "debian", major
	case "amzn":
		return "", ""
	}
	return "", ""
}

// readKV reads key=value lines.
func readKV(p string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(p)
	if err != nil || len(b) > 1<<20 {
		return out
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(ln), "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// detectUploadBuild works out what an analysis client for this core is built as: the engine from
// the bundle's host.txt or the executable's name, the product (PXC when Galera is loaded), the
// exact version from the package (host.txt's pkgver, then package.txt's rpm name, then the
// binary's strings), the OS from host.txt's os-release line, the architecture from the core.
// What it could not tell is said in notes.
func detectUploadBuild(beside, libDir string, chk *coreUploadCheck, facts *coreFacts) (coreCollected, []string) {
	var notes []string
	host := readKV(filepath.Join(beside, "host.txt"))
	out := coreCollected{Arch: chk.Arch}
	engine := strings.ToLower(host["engine"])
	galera := engine == "galera" || (facts != nil && facts.Hints.Galera)
	if engine == "galera" {
		engine = "mysql"
	}
	if engine == "" {
		engine = coreEngineOfExe(chk.Exe)
	}
	if engine == "" {
		engine = coreEngineOfExe(host["binary"])
	}
	pkgLine := ""
	if b, err := os.ReadFile(filepath.Join(beside, "package.txt")); err == nil && len(b) < 4096 {
		pkgLine = strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
	}
	pkg, pkgver := host["pkg"], host["pkgver"]
	if m := coreRPMName.FindStringSubmatch(pkgLine); m != nil {
		if pkg == "" {
			pkg = m[1]
		}
		if pkgver == "" {
			pkgver = m[2] + "-" + m[3]
		}
	} else if pkg == "" && pkgLine != "" {
		pkg, _, _ = strings.Cut(pkgLine, ":") // dpkg -S: "percona-server-server: /usr/sbin/mysqld"
	}
	if strings.Contains(pkg, "xtradb-cluster") {
		galera = true
	}
	out.Engine = engine
	out.Product = coreProductOfEngine(engine, galera)
	out.Package, out.PackageVersion = pkg, pkgver
	if chk.Binary != "" {
		out.Binary = path.Base(chk.Binary)
	} else if chk.Exe != "" {
		out.Binary = path.Base(chk.Exe)
	}
	if engine == "" {
		notes = append(notes, "the engine could not be told from the core or the bundle: say the product")
	}
	if v := coreCatalogVersion(pkgver); v != "" {
		out.Version = v
	} else if chk.Binary != "" && engine != "" {
		if v := coreBinaryVersion(filepath.Join(libDir, filepath.FromSlash(chk.Binary)), engine); v != "" {
			out.Version = v
			notes = append(notes, "the version "+v+" is read from the binary's strings (no package information came with the core): check it")
		}
	}
	if out.Version == "" && engine != "" {
		notes = append(notes, "the exact version could not be told: say it (the debug packages are per build)")
	}
	if out.Product != "" && out.Version != "" {
		out.Major = coreMajorOf(out.Product, out.Version)
	}
	if id, ver, ok := strings.Cut(host["os"], " "); ok || id != "" {
		out.OS, out.OSVersion = coreOSOf(id, ver)
	}
	if out.OS == "" {
		if m := coreELDist.FindStringSubmatch(pkgver); m != nil {
			out.OS, out.OSVersion = "oraclelinux", m[1]
			notes = append(notes, "the OS is taken from the package's release (el"+m[1]+"): an EL build, analysed on Oracle Linux "+m[1])
		} else {
			notes = append(notes, "the OS the server ran on could not be told: say it (an el8 and an el9 build are different binaries)")
		}
	}
	if a := coreArchName(host["arch"]); a != "" && chk.Arch != "" && a != chk.Arch {
		notes = append(notes, "host.txt says "+host["arch"]+" but the core is "+chk.Arch+": the core is believed")
	}
	if out.Arch == "" {
		out.Arch = coreArchName(host["arch"])
	}
	return out, notes
}
