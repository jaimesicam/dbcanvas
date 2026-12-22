package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// testCore builds a small ELF64 little-endian core: notes first, then LOAD segments.
type testSeg struct {
	vaddr, memsz, filesz uint64
	w                    bool
}

type testNote struct {
	name string
	typ  uint32
	desc []byte
}

func buildTestCore(machine uint16, notes []testNote, segs []testSeg) []byte {
	le := binary.LittleEndian
	var nb bytes.Buffer
	pad := func(b *bytes.Buffer) {
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	for _, n := range notes {
		var h [12]byte
		le.PutUint32(h[0:], uint32(len(n.name)+1))
		le.PutUint32(h[4:], uint32(len(n.desc)))
		le.PutUint32(h[8:], n.typ)
		nb.Write(h[:])
		nb.WriteString(n.name)
		nb.WriteByte(0)
		pad(&nb)
		nb.Write(n.desc)
		pad(&nb)
	}
	phnum := 1 + len(segs)
	phoff := uint64(64)
	off := phoff + uint64(phnum*56)
	noteOff := off
	off += uint64(nb.Len())
	var out bytes.Buffer
	eh := make([]byte, 64)
	copy(eh, "\x7fELF")
	eh[4], eh[5], eh[6] = 2, 1, 1
	le.PutUint16(eh[16:], 4)
	le.PutUint16(eh[18:], machine)
	le.PutUint64(eh[32:], phoff)
	le.PutUint16(eh[52:], 64)
	le.PutUint16(eh[54:], 56)
	le.PutUint16(eh[56:], uint16(phnum))
	out.Write(eh)
	ph := func(typ, flags uint32, o, va, fs, ms uint64) {
		b := make([]byte, 56)
		le.PutUint32(b[0:], typ)
		le.PutUint32(b[4:], flags)
		le.PutUint64(b[8:], o)
		le.PutUint64(b[16:], va)
		le.PutUint64(b[32:], fs)
		le.PutUint64(b[40:], ms)
		out.Write(b)
	}
	ph(ptNOTE, 0, noteOff, 0, uint64(nb.Len()), 0)
	data := off
	for _, s := range segs {
		fl := uint32(4)
		if s.w {
			fl |= pfW
		}
		ph(ptLOAD, fl, data, s.vaddr, s.filesz, s.memsz)
		data += s.filesz
	}
	out.Write(nb.Bytes())
	for _, s := range segs {
		out.Write(make([]byte, s.filesz))
	}
	return out.Bytes()
}

func ntFileDesc(entries []coreFileEntry) []byte {
	le := binary.LittleEndian
	var b bytes.Buffer
	var h [16]byte
	le.PutUint64(h[0:], uint64(len(entries)))
	le.PutUint64(h[8:], 4096)
	b.Write(h[:])
	for _, e := range entries {
		var r [24]byte
		le.PutUint64(r[0:], e.Start)
		le.PutUint64(r[8:], e.End)
		le.PutUint64(r[16:], e.Off)
		b.Write(r[:])
	}
	for _, e := range entries {
		b.WriteString(e.Path)
		b.WriteByte(0)
	}
	return b.Bytes()
}

func prpsinfo(pid int, fname, args string) []byte {
	d := make([]byte, 136)
	binary.LittleEndian.PutUint32(d[24:], uint32(pid))
	copy(d[40:56], fname)
	copy(d[56:136], args)
	return d
}

func prstatus(sig int, pid int) []byte {
	d := make([]byte, 336)
	binary.LittleEndian.PutUint16(d[12:], uint16(sig))
	binary.LittleEndian.PutUint32(d[32:], uint32(pid))
	return d
}

func siginfoKill(sig, code, sender int) []byte {
	d := make([]byte, 128)
	binary.LittleEndian.PutUint32(d[0:], uint32(sig))
	binary.LittleEndian.PutUint32(d[8:], uint32(int32(code)))
	binary.LittleEndian.PutUint32(d[16:], uint32(sender))
	return d
}

const pg = 4096

// A PXC core: galera.cache is a shared file mapping with no bytes in the core; the buffer pool is
// anonymous and excluded; mysqld and libgalera are mapped. Signal sent by another process.
func pxcTestCore() []byte {
	files := []coreFileEntry{
		{Start: 0x400000, End: 0x400000 + 4*pg, Off: 0, Path: "/usr/sbin/mysqld"},
		{Start: 0x7f0000000000, End: 0x7f0000000000 + 2*pg, Off: 0, Path: "/usr/lib64/galera4/libgalera_smm.so"},
		{Start: 0x7f1000000000, End: 0x7f1000000000 + 16*pg, Off: 0, Path: "/var/lib/mysql/galera.cache"},
	}
	notes := []testNote{
		{"CORE", ntPRSTATUS, prstatus(6, 4242)},
		{"CORE", ntPRSTATUS, prstatus(6, 4243)},
		{"CORE", ntPRSTATUS, prstatus(6, 4244)},
		{"CORE", ntPRPSINFO, prpsinfo(4242, "mysqld", "/usr/sbin/mysqld --wsrep-new-cluster")},
		{"CORE", ntSIGINFO, siginfoKill(6, 0, 1)},
		{"CORE", ntFILE, ntFileDesc(files)},
	}
	segs := []testSeg{
		{vaddr: 0x400000, memsz: 4 * pg, filesz: pg},                    // ELF header page only
		{vaddr: 0x7f0000000000, memsz: 2 * pg, filesz: pg},              // library header page
		{vaddr: 0x7f1000000000, memsz: 16 * pg, filesz: 0, w: true},     // galera.cache: not dumped
		{vaddr: 0x7f2000000000, memsz: 32 * pg, filesz: 0, w: true},     // buffer pool: DONTDUMP
		{vaddr: 0x7f3000000000, memsz: 8 * pg, filesz: 8 * pg, w: true}, // heap
	}
	return buildTestCore(183, notes, segs)
}

func TestCoreFactsPXC(t *testing.T) {
	b := pxcTestCore()
	f, err := parseCoreFacts(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	if f.Truncated || f.Arch != "aarch64" || f.Threads != 3 || f.Pid != 4242 {
		t.Fatalf("basics: truncated=%v arch=%s threads=%d pid=%d", f.Truncated, f.Arch, f.Threads, f.Pid)
	}
	if f.Exe != "/usr/sbin/mysqld" || !strings.Contains(f.Args, "wsrep-new-cluster") {
		t.Errorf("exe %q args %q", f.Exe, f.Args)
	}
	if f.Signal == nil || f.Signal.Name != "SIGABRT" || f.Signal.SenderPid != 1 || f.Signal.Self {
		t.Errorf("signal %+v", f.Signal)
	}
	if !f.Hints.Galera || f.Hints.GaleraCache == nil || f.Hints.GaleraCache.State != "absent" {
		t.Fatalf("galera hints %+v", f.Hints)
	}
	if len(f.Absent) != 1 || f.Absent[0].Kind != "galera-gcache" || f.Absent[0].Size != 16*pg {
		t.Fatalf("absent %+v", f.Absent)
	}
	if !strings.Contains(f.Absent[0].Why, "as it is now") {
		t.Errorf("the gcache why must say gdb reads the file on disk: %q", f.Absent[0].Why)
	}
	if f.Segments.Excluded != 1 || f.Segments.ExcludedBytes != 32*pg || f.Excluded[0].Start != "0x7f2000000000" {
		t.Errorf("excluded %+v %+v", f.Segments, f.Excluded)
	}
	if f.Filter.Source != "inferred" || f.Filter.Bits["file_shared"] != "off" || f.Filter.Bits["anon_private"] != "on" ||
		f.Filter.Bits["elf_headers"] != "on" || f.Filter.Bits["anon_shared"] != "unknown" {
		t.Errorf("inferred filter %+v", f.Filter)
	}
	if f.Hints.PGMain != nil {
		t.Errorf("a MySQL core has no PostgreSQL segment hint")
	}
	if len(f.ObjectList) != 2 {
		t.Errorf("objects %v (galera.cache is data, not an object)", f.ObjectList)
	}
	s := f.Summary()
	if !strings.Contains(s, "complete") || !strings.Contains(s, "galera.cache") {
		t.Errorf("summary %q", s)
	}
	// The JSON is what the readers load: the keys they use must be there.
	js, _ := json.Marshal(f)
	for _, k := range []string{`"truncated":false`, `"absent":[`, `"coredump_filter":{`, `"galera_cache":{`, `"threads":3`, `"excluded":[`} {
		if !strings.Contains(string(js), k) {
			t.Errorf("JSON lacks %s: %s", k, js)
		}
	}
}

func TestCoreFactsTruncated(t *testing.T) {
	b := pxcTestCore()
	cut := b[:len(b)-4*pg] // the heap's last four pages are gone
	f, err := parseCoreFacts(bytes.NewReader(cut), int64(len(cut)))
	if err != nil {
		t.Fatal(err)
	}
	if !f.Truncated || f.MissingBytes != 4*pg || f.Expected != int64(len(b)) {
		t.Fatalf("truncated=%v missing=%d expected=%d", f.Truncated, f.MissingBytes, f.Expected)
	}
	found := false
	for _, e := range f.Excluded {
		if strings.Contains(e.Why, "truncated") && e.Size == 4*pg {
			found = true
		}
	}
	if !found {
		t.Errorf("the cut-off part of the heap is not reported as truncated: %+v", f.Excluded)
	}
	if !strings.HasPrefix(f.Summary(), "TRUNCATED") {
		t.Errorf("summary %q", f.Summary())
	}
	// Cut inside the program headers: still an answer, not a crash.
	f2, err := parseCoreFacts(bytes.NewReader(b[:100]), 100)
	if err != nil || !f2.Truncated {
		t.Fatalf("header-cut core: %v %+v", err, f2)
	}
}

// PostgreSQL: the main segment (/dev/zero (deleted)) is in the core, a DSM segment is not; the
// filter comes from a DBCanvas note.
func TestCoreFactsPostgresAndFilterNote(t *testing.T) {
	files := []coreFileEntry{
		{Start: 0x400000, End: 0x400000 + 2*pg, Path: "/usr/pgsql-19/bin/postgres"},
		{Start: 0x7f5000000000, End: 0x7f5000000000 + 64*pg, Path: "/dev/zero (deleted)"},
		{Start: 0x7f6000000000, End: 0x7f6000000000 + 4*pg, Path: "/dev/shm/PostgreSQL.12345"},
	}
	notes := []testNote{
		{"CORE", ntPRSTATUS, prstatus(6, 3070)},
		{"CORE", ntPRPSINFO, prpsinfo(3070, "postgres", "postgres: app lab [local] idle")},
		{"CORE", ntSIGINFO, siginfoKill(6, -6, 3070)},
		{"CORE", ntFILE, ntFileDesc(files)},
		{"DBCANVAS", 1, []byte("writer=dbcanvas-core-writer\ncoredump_filter=00000033\nsynthesized_threads=0\n")},
	}
	segs := []testSeg{
		{vaddr: 0x400000, memsz: 2 * pg, filesz: pg},
		{vaddr: 0x7f5000000000, memsz: 64 * pg, filesz: 64 * pg, w: true},
		{vaddr: 0x7f6000000000, memsz: 4 * pg, filesz: 0, w: true},
	}
	b := buildTestCore(62, notes, segs)
	f, err := parseCoreFacts(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	if f.Arch != "x86_64" || f.Exe != "/usr/pgsql-19/bin/postgres" {
		t.Errorf("arch %s exe %s", f.Arch, f.Exe)
	}
	if f.Signal == nil || !f.Signal.Self || f.Signal.Code != -6 {
		t.Errorf("a backend that aborted itself: %+v", f.Signal)
	}
	if f.Hints.PGMain == nil || f.Hints.PGMain.State != "present" || f.Hints.PGMain.Size != 64*pg {
		t.Fatalf("PG main segment %+v", f.Hints.PGMain)
	}
	if len(f.Hints.PGDSM) != 1 || f.Hints.PGDSM[0].State != "absent" {
		t.Errorf("DSM %+v", f.Hints.PGDSM)
	}
	if len(f.Absent) != 1 || f.Absent[0].Kind != "pg-dsm" {
		t.Errorf("absent %+v", f.Absent)
	}
	if f.Filter.Source != "note" || f.Filter.Value != "0x33" || f.Filter.Bits["anon_shared"] != "on" ||
		f.Filter.Bits["file_shared"] != "off" || f.Filter.Bits["elf_headers"] != "on" {
		t.Errorf("filter from the note %+v", f.Filter)
	}
	if f.Writer["writer"] != "dbcanvas-core-writer" || f.Writer["synthesized_threads"] != 0 {
		t.Errorf("writer %v", f.Writer)
	}
}

// B10: the core writer's real note is type 0x44424301 with JSON (it carries the filter now).
func TestCoreFactsWriterJSONNote(t *testing.T) {
	notes := []testNote{
		{"CORE", ntPRSTATUS, prstatus(0, 3070)},
		{"DBCANVAS", ntDBCANVAS, []byte(`{"at": 1797908232.052, "coredump_filter": "00000033", "pid": 3070, "stopped": 57, "synthesized": [], "threads": 57, "v": 1, "writer": "dbcanvas-corewriter"}`)},
	}
	b := buildTestCore(62, notes, []testSeg{{vaddr: 0x400000, memsz: pg, filesz: pg}})
	f, err := parseCoreFacts(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	if f.Filter.Source != "note" || f.Filter.Value != "0x33" || f.Writer["writer"] != "dbcanvas-corewriter" || f.Writer["at"] != 1797908232.052 {
		t.Errorf("filter %+v writer %v", f.Filter, f.Writer)
	}
	if !strings.Contains(f.Summary(), "coredump_filter 0x33 (note)") {
		t.Errorf("summary %q", f.Summary())
	}
}

func TestCoreFactsSetFilterForms(t *testing.T) {
	for _, v := range []string{"33", "0x33", "00000033\n"} {
		f := &coreFacts{Filter: coreFilter{Bits: map[string]string{}}}
		if !f.setFilter(v, "beside") || f.Filter.Value != "0x33" || f.Filter.Bits["anon_private"] != "on" ||
			f.Filter.Bits["file_private"] != "off" || f.Filter.Bits["hugetlb_private"] != "on" {
			t.Errorf("%q -> %+v", v, f.Filter)
		}
	}
	f := &coreFacts{}
	if f.setFilter("garbage", "beside") {
		t.Error("garbage accepted")
	}
}

func TestCoreFactsRejectsNonCores(t *testing.T) {
	if _, err := parseCoreFacts(bytes.NewReader([]byte("hello")), 5); err == nil {
		t.Error("short file accepted")
	}
	b := pxcTestCore()
	binary.LittleEndian.PutUint16(b[16:], 2) // ET_EXEC
	if _, err := parseCoreFacts(bytes.NewReader(b), int64(len(b))); err == nil {
		t.Error("an executable accepted as a core")
	}
}

// With CORE_FACTS_SAMPLE pointing at a real core (e.g. from gcore of a small program), the parser
// must read it without error and find its threads and files.
func TestCoreFactsSampleCore(t *testing.T) {
	p := os.Getenv("CORE_FACTS_SAMPLE")
	if p == "" {
		t.Skip("CORE_FACTS_SAMPLE not set")
	}
	fh, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	st, _ := fh.Stat()
	f, err := parseCoreFacts(fh, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	if f.Threads == 0 || len(f.ObjectList) == 0 {
		t.Fatalf("threads %d objects %v", f.Threads, f.ObjectList)
	}
	js, _ := json.MarshalIndent(f, "", " ")
	t.Logf("%s", js)
}

func TestCoreFilterCandidates(t *testing.T) {
	c := coreFilterCandidates("/coredumps/core.1", "/coredumps/bundle")
	if c[0] != "/coredumps/bundle/proc/coredump_filter.txt" || !coreTestHas(c, "/coredumps/bundle/coredump_filter") || !coreTestHas(c, "/coredumps/core.1.coredump_filter") ||
		!coreTestHas(c, "/coredumps/coredump_filter") {
		t.Errorf("%v", c)
	}
	b, fb := coreFactsPaths("/coredumps/core.mysqld.1")
	if b != "/coredumps/core.mysqld.1.readers/core-facts.json" || fb != coreStateDir+"/core.mysqld.1.readers/core-facts.json" {
		t.Errorf("%s %s", b, fb)
	}
}

func coreTestHas(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// P-14: the collector writes <core>.beside/proc/coredump_filter.txt ("00000033"), and the live
// writer's writer.json carries "coredump_filter": "00000033"; both must be found.
func TestCoreFilterScriptBeside(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	core := dir + "/core.postgres.20917"
	beside := core + ".beside"
	_ = os.MkdirAll(beside+"/proc", 0o755)
	run := func() (string, string) {
		out, _ := exec.Command("sh", "-c", coreFilterScript(core, beside)).CombinedOutput()
		p, v, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		return p, v
	}
	if p, v := run(); p != "" || v != "" {
		t.Errorf("nothing there, got %q %q", p, v)
	}
	_ = os.WriteFile(beside+"/writer.json", []byte(`{"ok": true, "coredump_filter": "00000033", "mappings": 812}`+"\n"), 0o644)
	p, v := run()
	var f coreFacts
	if p != beside+"/writer.json" || !f.setFilter(v, "beside") || f.Filter.Value != "0x33" {
		t.Errorf("writer.json: %q %q %+v", p, v, f.Filter)
	}
	_ = os.WriteFile(beside+"/proc/coredump_filter.txt", []byte("00000033\n"), 0o644)
	p, v = run()
	if p != beside+"/proc/coredump_filter.txt" || !f.setFilter(v, "beside") || f.Filter.Bits["anon_shared"] != "on" {
		t.Errorf("proc file: %q %q %+v", p, v, f.Filter)
	}
}
