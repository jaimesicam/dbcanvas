package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

// coreprep_facts.go — the core check: what is in a core file and what is not, read from the ELF
// headers and notes alone (no gdb, no debug packages, no python on the client).
//
// The result is the **core facts** object. It is computed once per core by the preparation's
// "check" step and is used by:
//
//   - Go (verdict, page): truncated?, signal, threads, coredump_filter, what is absent;
//   - the readers: written on the analysis client as JSON at coreFactsPath(core)
//     ("<core>.readers/core-facts.json", or under coreStateDir when the core's directory is
//     read-only), and that path is given to gdb as the convenience variable $dbc_core_facts
//     (coreGDBOpts.FactsPath); a reader does
//         p = gdb.convenience_variable("dbc_core_facts"); facts = json.load(open(p.string()))
//     and, before reading memory at an address, checks facts["absent"] and facts["excluded"]
//     so that bytes gdb would fetch from a file on disk *as it is now* (galera.cache, a
//     PostgreSQL DSM segment) are reported "absent", never shown.
//
// Shape (version 1; every address is a "0x…" string, sizes are bytes):
//
//	{ "v": 1, "core": "/coredumps/core.123", "size": 906000000, "expected_size": 906000000,
//	  "truncated": false, "missing_bytes": 0, "arch": "aarch64",
//	  "exe": "/usr/sbin/mysqld", "args": "/usr/sbin/mysqld --basedir=/usr", "pid": 1234,
//	  "threads": 57,
//	  "signal": {"no": 6, "name": "SIGABRT", "code": 0, "sender_pid": 1, "self": false, "addr": ""},
//	  "objects": ["/usr/sbin/mysqld", "/usr/lib64/libc.so.6", …],
//	  "coredump_filter": {"value": "0x33", "source": "note|beside|inferred|unknown",
//	                      "bits": {"anon_private": "on|off|unknown", "anon_shared": …,
//	                               "file_private": …, "file_shared": …, "elf_headers": …,
//	                               "hugetlb_private": …, "hugetlb_shared": …,
//	                               "dax_private": …, "dax_shared": …}},
//	  "segments": {"count": 812, "dumped_bytes": …, "memory_bytes": …, "excluded": 3, "excluded_bytes": …},
//	  "absent": [{"start": "0x…", "end": "0x…", "size": …, "dumped": 0, "path": "/var/lib/mysql/galera.cache",
//	              "kind": "galera-gcache|pg-dsm|shared-memory|memfd|file-shared",
//	              "state": "absent|partial", "why": "…"}],
//	  "excluded": [{"start": "0x…", "size": …, "why": "…"}],      # anonymous memory left out, largest first (10)
//	  "hints": {"galera": true,
//	            "galera_cache": {"path": …, "size": …, "state": "present|partial|absent"},
//	            "pg_main_segment": {"path": "/dev/zero (deleted)", "size": …, "state": …},
//	            "pg_dsm": [{…}]},
//	  "writer": {"name": "dbcanvas-core-writer", "synthesized_threads": 3, …},   # from a DBCANVAS note
//	  "notes": ["…"] }
//
// coredump_filter is not recorded by the kernel in a core. It is taken, in order, from a note
// named "DBCANVAS" (type 1, text "key=value" lines, written by DBCanvas's own core writer, key
// coredump_filter), from a file beside the core (coreFilterCandidates: what the collector copies
// from /proc/<pid>/coredump_filter), and otherwise inferred bit by bit from what the core holds.

// coreFacts is the core check's result. See the file comment for the JSON shape.
type coreFacts struct {
	V            int             `json:"v"`
	Core         string          `json:"core"`
	Size         int64           `json:"size"`
	Expected     int64           `json:"expected_size"`
	Truncated    bool            `json:"truncated"`
	MissingBytes int64           `json:"missing_bytes,omitempty"`
	Arch         string          `json:"arch"`
	Exe          string          `json:"exe,omitempty"`
	Args         string          `json:"args,omitempty"`
	Pid          int             `json:"pid,omitempty"`
	Threads      int             `json:"threads"`
	Signal       *coreSignal     `json:"signal,omitempty"`
	ObjectList   []string        `json:"objects,omitempty"`
	Objects      int             `json:"-"`
	Filter       coreFilter      `json:"coredump_filter"`
	Segments     coreSegStats    `json:"segments"`
	Absent       []coreMapping   `json:"absent"`
	Excluded     []coreRange     `json:"excluded"`
	Hints        coreHints       `json:"hints"`
	Writer       map[string]any  `json:"writer,omitempty"`
	Notes        []string        `json:"notes,omitempty"`
	files        []coreFileEntry // NT_FILE, for tests and lookups
	isObject     map[string]bool // mapped files that are ELF objects (see classify)
}

type coreSignal struct {
	No        int    `json:"no"`
	Name      string `json:"name"`
	Code      int    `json:"code"`
	SenderPid int    `json:"sender_pid,omitempty"`
	Self      bool   `json:"self"`
	Addr      string `json:"addr,omitempty"`
}

type coreFilter struct {
	Value  string            `json:"value,omitempty"`
	Source string            `json:"source"`
	Bits   map[string]string `json:"bits"`
}

type coreSegStats struct {
	Count         int   `json:"count"`
	DumpedBytes   int64 `json:"dumped_bytes"`
	MemoryBytes   int64 `json:"memory_bytes"`
	Excluded      int   `json:"excluded"`
	ExcludedBytes int64 `json:"excluded_bytes"`
}

type coreMapping struct {
	Start  string `json:"start"`
	End    string `json:"end"`
	Size   int64  `json:"size"`
	Dumped int64  `json:"dumped"`
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	State  string `json:"state"` // present | partial | absent
	Why    string `json:"why,omitempty"`
}

type coreRange struct {
	Start string `json:"start"`
	Size  int64  `json:"size"`
	Why   string `json:"why"`
}

type coreHints struct {
	Galera      bool          `json:"galera"`
	GaleraCache *coreMapping  `json:"galera_cache,omitempty"`
	PGMain      *coreMapping  `json:"pg_main_segment,omitempty"`
	PGDSM       []coreMapping `json:"pg_dsm,omitempty"`
}

type coreFileEntry struct {
	Start, End, Off uint64
	Path            string
}

type corePhdr struct {
	Type, Flags               uint32
	Off, Vaddr, Filesz, Memsz uint64
}

// coredump_filter bits, in kernel order (Documentation/filesystems/proc.rst).
var coreFilterBits = []string{"anon_private", "anon_shared", "file_private", "file_shared",
	"elf_headers", "hugetlb_private", "hugetlb_shared", "dax_private", "dax_shared"}

const (
	ntPRSTATUS = 1
	ntPRPSINFO = 3
	ntSIGINFO  = 0x53494749
	ntFILE     = 0x46494c45
	ntDBCANVAS = 0x44424301 // the DBCanvas core writer's note (JSON)
	ptLOAD     = 1
	ptNOTE     = 4
	pfW        = 2
	// The most note bytes read: a thousand threads with x86 XSAVE notes is about 3 MB.
	coreNoteCap = 64 << 20
)

var coreSigNames = map[int]string{1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP",
	6: "SIGABRT", 7: "SIGBUS", 8: "SIGFPE", 9: "SIGKILL", 10: "SIGUSR1", 11: "SIGSEGV", 12: "SIGUSR2",
	13: "SIGPIPE", 14: "SIGALRM", 15: "SIGTERM", 19: "SIGSTOP", 24: "SIGXCPU", 25: "SIGXFSZ", 31: "SIGSYS"}

// parseCoreFacts reads a core's ELF header, program headers and notes through r. size is the
// file's length on disk (the truncation check compares the two).
func parseCoreFacts(r io.ReaderAt, size int64) (*coreFacts, error) {
	f := &coreFacts{V: 1, Size: size, Absent: []coreMapping{}, Excluded: []coreRange{},
		Filter: coreFilter{Source: "unknown", Bits: map[string]string{}}}
	eh := make([]byte, 64)
	if n, err := r.ReadAt(eh, 0); n < 64 {
		return nil, fmt.Errorf("not a core file: %d bytes of header (%v)", n, err)
	}
	if string(eh[:4]) != "\x7fELF" {
		return nil, fmt.Errorf("not an ELF file")
	}
	if eh[4] != 2 || eh[5] != 1 {
		return nil, fmt.Errorf("only 64-bit little-endian cores are read (class %d, data %d)", eh[4], eh[5])
	}
	le := binary.LittleEndian
	if t := le.Uint16(eh[16:]); t != 4 {
		return nil, fmt.Errorf("ELF type %d is not a core (4)", t)
	}
	switch m := le.Uint16(eh[18:]); m {
	case 62:
		f.Arch = "x86_64"
	case 183:
		f.Arch = "aarch64"
	default:
		f.Arch = "machine-" + strconv.Itoa(int(m))
	}
	phoff, shoff := le.Uint64(eh[32:]), le.Uint64(eh[40:])
	phentsize, phnum := int(le.Uint16(eh[54:])), int(le.Uint16(eh[56:]))
	if phentsize != 56 {
		return nil, fmt.Errorf("unexpected program header size %d", phentsize)
	}
	if phnum == 0xffff { // PN_XNUM: the real count is section 0's sh_info
		sh := make([]byte, 64)
		if _, err := r.ReadAt(sh, int64(shoff)); err != nil {
			return nil, fmt.Errorf("read section 0 for the segment count: %w", err)
		}
		phnum = int(le.Uint32(sh[44:]))
	}
	pb := make([]byte, phnum*56)
	if n, _ := r.ReadAt(pb, int64(phoff)); n < len(pb) {
		f.Truncated = true
		f.Notes = append(f.Notes, "the core ends inside its own program headers")
		pb = pb[:n-n%56]
	}
	var phs []corePhdr
	for i := 0; i+56 <= len(pb); i += 56 {
		phs = append(phs, corePhdr{Type: le.Uint32(pb[i:]), Flags: le.Uint32(pb[i+4:]), Off: le.Uint64(pb[i+8:]),
			Vaddr: le.Uint64(pb[i+16:]), Filesz: le.Uint64(pb[i+32:]), Memsz: le.Uint64(pb[i+40:])})
	}

	// Truncation: every segment's bytes must be inside the file.
	var expected int64
	for _, p := range phs {
		if e := int64(p.Off + p.Filesz); p.Filesz > 0 && e > expected {
			expected = e
		}
	}
	if expected < int64(phoff)+int64(len(pb)) {
		expected = int64(phoff) + int64(len(pb))
	}
	f.Expected = expected
	if size < expected {
		f.Truncated, f.MissingBytes = true, expected-size
	}

	// Notes.
	var prstatus int
	gotFile := false
	for _, p := range phs {
		if p.Type != ptNOTE || p.Filesz == 0 {
			continue
		}
		n := p.Filesz
		if n > coreNoteCap {
			n = coreNoteCap
			f.Notes = append(f.Notes, "notes longer than 64 MB: only the first 64 MB were read")
		}
		if int64(p.Off) >= size {
			continue
		}
		if int64(p.Off+n) > size {
			n = uint64(size) - p.Off
		}
		nb := make([]byte, n)
		got, _ := r.ReadAt(nb, int64(p.Off))
		nb = nb[:got]
		for o := 0; o+12 <= len(nb); {
			namesz, descsz, typ := int(le.Uint32(nb[o:])), int(le.Uint32(nb[o+4:])), le.Uint32(nb[o+8:])
			o += 12
			name := ""
			if o+namesz <= len(nb) {
				name = strings.TrimRight(string(nb[o:o+namesz]), "\x00")
			}
			o += (namesz + 3) &^ 3
			if o+descsz > len(nb) || descsz < 0 {
				break
			}
			desc := nb[o : o+descsz]
			o += (descsz + 3) &^ 3
			switch {
			case name == "CORE" && typ == ntPRSTATUS:
				prstatus++
				if prstatus == 1 && len(desc) >= 36 {
					if f.Pid == 0 {
						f.Pid = int(int32(le.Uint32(desc[32:])))
					}
					if f.Signal == nil {
						if sig := int(le.Uint16(desc[12:])); sig != 0 {
							f.Signal = &coreSignal{No: sig, Name: coreSigNames[sig]}
						}
					}
				}
			case name == "CORE" && typ == ntPRPSINFO && len(desc) >= 136:
				f.Pid = int(int32(le.Uint32(desc[24:])))
				f.Exe = cstring(desc[40:56])
				f.Args = strings.TrimSpace(cstring(desc[56:136]))
			case name == "CORE" && typ == ntSIGINFO && len(desc) >= 24:
				s := &coreSignal{No: int(int32(le.Uint32(desc[0:]))), Code: int(int32(le.Uint32(desc[8:])))}
				s.Name = coreSigNames[s.No]
				switch {
				case s.Code <= 0: // SI_USER, SI_QUEUE, SI_TKILL …: sent by a process
					s.SenderPid = int(int32(le.Uint32(desc[16:])))
				case s.No == 4 || s.No == 7 || s.No == 8 || s.No == 11 || s.No == 5:
					s.Addr = fmt.Sprintf("0x%x", le.Uint64(desc[16:]))
				}
				f.Signal = s
			case name == "CORE" && typ == ntFILE && len(desc) >= 16:
				gotFile = true
				f.files = parseNTFile(desc)
			case name == "DBCANVAS" && typ == ntDBCANVAS:
				// the DBCanvas core writer's note: JSON {writer, v, pid, at, threads, stopped, synthesized, coredump_filter}
				var m map[string]any
				if json.Unmarshal(bytes.TrimRight(desc, "\x00"), &m) == nil {
					f.Writer = map[string]any{}
					for k, v := range m {
						if k == "coredump_filter" {
							if s, ok := v.(string); ok {
								f.setFilter(s, "note")
							}
							continue
						}
						f.Writer[k] = v
					}
				}
			case name == "DBCANVAS" && typ == 1:
				f.Writer = map[string]any{}
				for _, ln := range strings.Split(string(desc), "\n") {
					k, v, ok := strings.Cut(strings.TrimSpace(ln), "=")
					if !ok {
						continue
					}
					if k == "coredump_filter" {
						f.setFilter(v, "note")
						continue
					}
					if n, err := strconv.Atoi(v); err == nil {
						f.Writer[k] = n
					} else {
						f.Writer[k] = v
					}
				}
			}
		}
	}
	f.Threads = prstatus
	if f.Signal != nil && f.Pid != 0 && f.Signal.SenderPid == f.Pid {
		f.Signal.Self = true
	}
	if !gotFile {
		f.Notes = append(f.Notes, "no NT_FILE note: the core does not list its mapped files, so gdb cannot find the libraries by itself")
	}

	// The executable: the mapped file whose name the kernel recorded (fname is cut to 15 chars).
	seen := map[string]bool{}
	for _, e := range f.files {
		b := path.Base(e.Path)
		if f.Exe != "" && !strings.HasPrefix(f.Exe, "/") && strings.HasPrefix(b, f.Exe) && e.Off == 0 {
			f.Exe = e.Path
		}
		if strings.HasPrefix(b, "libgalera") {
			f.Hints.Galera = true
		}
	}
	f.classify(phs)
	for _, e := range f.files {
		if !seen[e.Path] && f.isObject[e.Path] {
			seen[e.Path] = true
			f.ObjectList = append(f.ObjectList, e.Path)
		}
	}
	f.Objects = len(f.ObjectList)
	return f, nil
}

func cstring(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

func parseNTFile(d []byte) []coreFileEntry {
	le := binary.LittleEndian
	count := le.Uint64(d[0:])
	if count > 1<<20 || 16+count*24 > uint64(len(d)) {
		return nil
	}
	es := make([]coreFileEntry, count)
	o := 16
	for i := range es {
		es[i] = coreFileEntry{Start: le.Uint64(d[o:]), End: le.Uint64(d[o+8:]), Off: le.Uint64(d[o+16:])}
		o += 24
	}
	names := strings.Split(string(d[o:]), "\x00")
	for i := range es {
		if i < len(names) {
			es[i].Path = names[i]
		}
	}
	return es
}

// coreLooksLikeObject: an ELF object gdb needs (the executable or a shared library), as opposed
// to a data file, a shared-memory segment or a device.
func coreLooksLikeObject(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "(deleted)") || strings.HasPrefix(p, "/dev/") ||
		strings.HasPrefix(p, "/SYSV") || strings.HasPrefix(p, "/memfd:") {
		return false
	}
	b := path.Base(p)
	if strings.Contains(b, ".so") {
		return true
	}
	return coreEngineOfExe(p) != "" || strings.Contains(p, "/bin/") || strings.Contains(p, "/sbin/")
}

// coreMapKind names a mapping whose absence matters, or "" for an ordinary one.
func coreMapKind(p string) string {
	b := path.Base(p)
	switch {
	case b == "galera.cache" || strings.HasPrefix(b, "gcache.page"):
		return "galera-gcache"
	case strings.HasPrefix(p, "/dev/shm/PostgreSQL."):
		return "pg-dsm"
	case strings.HasPrefix(p, "/dev/zero"), strings.HasPrefix(p, "/SYSV"), strings.HasPrefix(p, "/anon_hugepage"),
		strings.HasPrefix(b, "anon_hugepage"):
		return "shared-memory"
	case strings.HasPrefix(p, "/memfd:"):
		return "memfd"
	}
	return ""
}

var coreKindWhy = map[string]string{
	"galera-gcache": "Galera's write-set cache is a shared file mapping: its bytes are not in the core, and gdb would read the file on disk as it is now",
	"pg-dsm":        "a PostgreSQL dynamic shared memory segment: not in the core unless coredump_filter has bit 1 (anonymous shared)",
	"shared-memory": "shared memory: in the core only when coredump_filter has bit 1 (bit 6 for huge pages)",
	"memfd":         "a memfd mapping: shared memory, in the core only when coredump_filter has bit 1",
	"file-shared":   "a writable shared file mapping: not in the core (coredump_filter bit 3 is off by default); gdb would read the file on disk as it is now",
}

// classify works out, for every mapped file, how much of it the core holds, and from that the
// absent mappings, the excluded anonymous memory, the engine hints and an inferred filter.
func (f *coreFacts) classify(phs []corePhdr) {
	type seg struct {
		lo, hi, dumpedHi uint64
		origHi           uint64 // vaddr + filesz as the header says, before truncation
		w, x, none       bool   // writable, executable, no access at all (a guard page)
		inFile           bool
	}
	var segs []seg
	for _, p := range phs {
		if p.Type != ptLOAD {
			continue
		}
		fs := p.Filesz
		// What is actually in the file when the core is truncated.
		if int64(p.Off) >= f.Size {
			fs = 0
		} else if int64(p.Off+fs) > f.Size {
			fs = uint64(f.Size) - p.Off
		}
		segs = append(segs, seg{lo: p.Vaddr, hi: p.Vaddr + p.Memsz, dumpedHi: p.Vaddr + fs,
			origHi: p.Vaddr + p.Filesz, w: p.Flags&pfW != 0, x: p.Flags&1 != 0, none: p.Flags&7 == 0})
		f.Segments.Count++
		f.Segments.DumpedBytes += int64(fs)
		f.Segments.MemoryBytes += int64(p.Memsz)
	}
	sort.Slice(segs, func(i, j int) bool { return segs[i].lo < segs[j].lo })
	overlap := func(a0, a1, b0, b1 uint64) uint64 {
		lo, hi := a0, a1
		if b0 > lo {
			lo = b0
		}
		if b1 < hi {
			hi = b1
		}
		if hi > lo {
			return hi - lo
		}
		return 0
	}
	// For each file entry: dumped bytes and writability.
	infer := map[string][2]int{} // bit -> {seen on, seen off}
	note := func(bit string, on bool) {
		v := infer[bit]
		if on {
			v[0]++
		} else {
			v[1]++
		}
		infer[bit] = v
	}
	// An ELF object is a file with an executable mapping (or the executable itself, or a name
	// that looks like one): its writable private part is relocated data, not a shared mapping.
	objs := map[string]bool{}
	if f.Exe != "" {
		objs[f.Exe] = true
	}
	for _, e := range f.files {
		if coreLooksLikeObject(e.Path) {
			objs[e.Path] = true
			continue
		}
		for _, s := range segs {
			if s.x && s.lo < e.End && s.hi > e.Start {
				objs[e.Path] = true
				break
			}
		}
	}
	f.isObject = objs
	for _, e := range f.files {
		var dumped uint64
		w := false
		for i := range segs {
			s := &segs[i]
			if s.hi <= e.Start || s.lo >= e.End {
				continue
			}
			s.inFile = true
			dumped += overlap(e.Start, e.End, s.lo, s.dumpedHi)
			w = w || s.w
		}
		size := e.End - e.Start
		state := "absent"
		switch {
		case dumped >= size:
			state = "present"
		case dumped > 0:
			state = "partial"
		}
		m := coreMapping{Start: fmt.Sprintf("0x%x", e.Start), End: fmt.Sprintf("0x%x", e.End), Size: int64(size),
			Dumped: int64(dumped), Path: e.Path, State: state}
		kind := coreMapKind(e.Path)
		switch kind {
		case "galera-gcache":
			cp := m
			cp.Kind = kind
			f.Hints.GaleraCache = &cp
			note("file_shared", dumped > 0) // mapped MAP_SHARED by gcache
		case "pg-dsm":
			cp := m
			cp.Kind = kind
			f.Hints.PGDSM = append(f.Hints.PGDSM, cp)
			note("anon_shared", dumped > 0)
		case "shared-memory":
			if f.Hints.PGMain == nil || int64(size) > f.Hints.PGMain.Size {
				cp := m
				cp.Kind = kind
				f.Hints.PGMain = &cp
			}
			if strings.Contains(e.Path, "hugepage") {
				note("hugetlb_shared", dumped > 0)
			} else {
				note("anon_shared", dumped > 0)
			}
		case "memfd":
			note("anon_shared", dumped > 0)
		}
		if kind == "" && w && !objs[e.Path] {
			kind = "file-shared"
			note("file_shared", dumped > 0)
		}
		if e.Off == 0 && objs[e.Path] && !w {
			// The first page of an ELF object is dumped when bit 4 is on.
			note("elf_headers", dumped > 0)
		}
		if kind != "" && state != "present" {
			m.Kind, m.Why = kind, coreKindWhy[kind]
			f.Absent = append(f.Absent, m)
		}
	}
	// A PostgreSQL main segment is only a hint when the core is PostgreSQL's.
	if f.Hints.PGMain != nil && coreEngineOfExe(f.Exe) != "postgres" {
		f.Hints.PGMain = nil
	}
	// Anonymous memory (no file behind it) that the core left out.
	for _, s := range segs {
		if s.inFile {
			continue
		}
		if s.dumpedHi > s.lo {
			note("anon_private", true)
		}
		if miss := s.hi - s.dumpedHi; miss > 0 && !s.none {
			why := "left out by the kernel: MADV_DONTDUMP (e.g. the InnoDB buffer pool with innodb_buffer_pool_in_core_file=OFF) or coredump_filter"
			if s.dumpedHi < s.origHi {
				why = "cut off: the core file is truncated"
			}
			f.Segments.Excluded++
			f.Segments.ExcludedBytes += int64(miss)
			f.Excluded = append(f.Excluded, coreRange{Start: fmt.Sprintf("0x%x", s.dumpedHi), Size: int64(miss), Why: why})
		}
	}
	sort.Slice(f.Excluded, func(i, j int) bool { return f.Excluded[i].Size > f.Excluded[j].Size })
	if len(f.Excluded) > 10 {
		f.Excluded = f.Excluded[:10]
	}
	if f.Filter.Source == "unknown" {
		f.Filter.Source = "inferred"
		for _, b := range coreFilterBits {
			v := infer[b]
			switch {
			case v[0] > 0:
				f.Filter.Bits[b] = "on"
			case v[1] > 0:
				f.Filter.Bits[b] = "off"
			default:
				f.Filter.Bits[b] = "unknown"
			}
		}
	}
	if f.Truncated {
		f.Notes = append(f.Notes, fmt.Sprintf("the core is truncated: %d of %d bytes (systemd-coredump cuts at 1–2 GiB by default); what lies past the end resolves to nothing",
			f.Size, f.Expected))
	}
}

// setFilter records a coredump_filter value ("33", "0x33", "00000033") from a note or a file.
func (f *coreFacts) setFilter(v, source string) bool {
	v = strings.TrimSpace(v)
	n, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(v, "0x"), "0X"), 16, 32)
	if err != nil || v == "" {
		return false
	}
	f.Filter.Value, f.Filter.Source = fmt.Sprintf("0x%x", n), source
	f.Filter.Bits = map[string]string{}
	for i, b := range coreFilterBits {
		f.Filter.Bits[b] = map[bool]string{true: "on", false: "off"}[n>>uint(i)&1 == 1]
	}
	return true
}

// Summary is the check step's one line.
func (f *coreFacts) Summary() string {
	var parts []string
	if f.Truncated {
		parts = append(parts, fmt.Sprintf("TRUNCATED: %s of %s", humanBytes(float64(f.Size)), humanBytes(float64(f.Expected))))
	} else {
		parts = append(parts, "complete, "+humanBytes(float64(f.Size)))
	}
	if f.Filter.Value != "" {
		parts = append(parts, "coredump_filter "+f.Filter.Value+" ("+f.Filter.Source+")")
	} else {
		parts = append(parts, "coredump_filter not recorded (inferred from the core)")
	}
	if n := len(f.Absent); n > 0 {
		var names []string
		for i, m := range f.Absent {
			if i == 3 {
				names = append(names, "…")
				break
			}
			names = append(names, path.Base(m.Path))
		}
		parts = append(parts, fmt.Sprintf("%d mapping(s) not in the core: %s", n, strings.Join(names, ", ")))
	}
	if f.Segments.ExcludedBytes > 0 {
		parts = append(parts, humanBytes(float64(f.Segments.ExcludedBytes))+" of anonymous memory left out")
	}
	if f.Hints.PGMain != nil {
		parts = append(parts, "PostgreSQL shared memory "+f.Hints.PGMain.State)
	}
	return strings.Join(parts, "; ")
}

// ---------------------------------------------------------------- reading on the client

// coreRemoteReader reads byte ranges of a file on the analysis client, so the check needs only
// coreutils there. Header, program headers and notes are a few reads; nothing else is fetched.
type coreRemoteReader struct {
	ctx  context.Context
	a    *App
	cid  string
	file string
}

func (r *coreRemoteReader) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	res, err := r.a.engCtx(r.ctx).Exec(r.ctx, r.cid, []string{"sh", "-c",
		`tail -c +"$OFF" "$F" 2>/dev/null | head -c "$N" | base64 | tr -d '\n'`},
		[]string{"F=" + r.file, "OFF=" + strconv.FormatInt(off+1, 10), "N=" + strconv.Itoa(len(p))})
	if err != nil {
		return 0, err
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(res.Stdout))
	if err != nil {
		return 0, fmt.Errorf("read %s at %d: %w", r.file, off, err)
	}
	n := copy(p, b)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// coreFilterCandidates are the files beside a core that can hold its coredump_filter, in order.
func coreFilterCandidates(core, beside string) []string {
	dir := path.Dir(core)
	var c []string
	if beside != "" {
		// the collector writes proc/coredump_filter.txt (dbcanvas-core-collect.sh)
		c = append(c, path.Join(beside, "proc", "coredump_filter.txt"), path.Join(beside, "coredump_filter.txt"),
			path.Join(beside, "coredump_filter"), path.Join(beside, "proc", "coredump_filter"))
	}
	return append(c, core+".coredump_filter", core+".proc/coredump_filter",
		path.Join(dir, "coredump_filter"), path.Join(dir, "proc", "coredump_filter"))
}

// coreFilterScript prints "<file> <value>" for the first candidate file that holds the core's
// coredump_filter, or, failing those, the value the live core writer recorded in writer.json.
func coreFilterScript(core, beside string) string {
	var sb strings.Builder
	for _, c := range coreFilterCandidates(core, beside) {
		fmt.Fprintf(&sb, "[ -r %s ] && { printf '%%s ' %s; head -c 32 %s; echo; exit 0; }\n",
			gdbShellArg(c), gdbShellArg(c), gdbShellArg(c))
	}
	if beside != "" {
		w := gdbShellArg(path.Join(beside, "writer.json"))
		sb.WriteString("W=" + w + "\n")
		sb.WriteString(`[ -r "$W" ] && v=$(sed -n 's/.*"coredump_filter": *"\([0-9a-fA-Fx]*\)".*/\1/p' "$W" | head -1) && [ -n "$v" ] && { printf '%s %s\n' "$W" "$v"; exit 0; }
`)
	}
	return sb.String() + "exit 0"
}

// coreFactsRemote runs the core check against a core on the analysis client.
func (a *App) coreFactsRemote(ctx context.Context, cid, core, beside string) (*coreFacts, error) {
	res, err := a.engCtx(ctx).Exec(ctx, cid, []string{"sh", "-c", `stat -L -c %s "$F"`}, []string{"F=" + core})
	if err != nil {
		return nil, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(res.Stdout), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot read its size (%s)", core, lastLines(strings.TrimSpace(res.Stderr+res.Stdout), 120))
	}
	f, err := parseCoreFacts(&coreRemoteReader{ctx: ctx, a: a, cid: cid, file: core}, size)
	if err != nil {
		return nil, err
	}
	f.Core = core
	if f.Filter.Source != "note" {
		if r, err := a.engCtx(ctx).Exec(ctx, cid, []string{"sh", "-c", coreFilterScript(core, beside)}, nil); err == nil {
			if p, v, ok := strings.Cut(strings.TrimSpace(r.Stdout), " "); ok && f.setFilter(v, "beside") {
				f.Notes = append(f.Notes, "coredump_filter read from "+p)
			}
		}
	}
	return f, nil
}

// coreFactsPath is where core-facts.json goes on the client: beside the core when its directory
// is writable, else under coreStateDir.
func coreFactsPaths(core string) (beside, fallback string) {
	return core + ".readers/core-facts.json",
		path.Join(coreStateDir, coreSafeName(path.Base(core))+".readers", "core-facts.json")
}

// coreFactsStore writes the facts on the client and returns the path used.
func (a *App) coreFactsStore(ctx context.Context, cid, core string, f *coreFacts) (string, error) {
	b, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	p1, p2 := coreFactsPaths(core)
	script := `cat > /tmp/.dbc-core-facts.$$ || exit 1
for p in "$P1" "$P2"; do
  d=$(dirname "$p")
  if mkdir -p "$d" 2>/dev/null && [ -w "$d" ] && cp /tmp/.dbc-core-facts.$$ "$p" 2>/dev/null; then
    rm -f /tmp/.dbc-core-facts.$$; echo "$p"; exit 0
  fi
done
rm -f /tmp/.dbc-core-facts.$$
exit 1`
	res, err := a.engCtx(ctx).ExecInput(ctx, cid, "", []string{"sh", "-c", script},
		[]string{"P1=" + p1, "P2=" + p2}, b)
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "", fmt.Errorf("neither %s nor %s is writable", path.Dir(p1), path.Dir(p2))
	}
	return strings.TrimSpace(res.Stdout), nil
}
