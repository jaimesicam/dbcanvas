package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
)

// opscapturetrim.go: the collector's archive on its way to disk. Members are copied one by one, so
// its size does not matter; what the options leave out is not copied, and dbcanvas-extra/ is added.

// opsTailMax is the most of one cut log that is held in memory: its last lines, whatever they weigh.
const opsTailMax = 64 << 20

type opsTrimmed struct {
	objects    int    // object files copied
	operator   string // whose custom resources are in it
	firstError string // from errors.txt
}

// opsIsLogOfContainer says whether a member is a container's output, in either layout. The two tools the
// collector runs in a PostgreSQL pod are written beside the logs and are not one.
func opsIsLogOfContainer(parts []string) bool {
	if len(parts) != 3 || parts[0]+"/" == opsExtraDir {
		return false
	}
	switch parts[2] {
	case "logs.txt":
		return true
	case "patronictl-list.log", "pgbackrest-info.log":
		return false
	}
	return opIsContainerLog(parts)
}

// opsTrimArchive copies the archive in r to w. info gets what was cut, and is written into it.
func opsTrimArchive(w io.Writer, r io.Reader, info *opsCaptureInfo, v opsCollector, extra map[string][]byte, scrub func(string) string) (opsTrimmed, error) {
	var got opsTrimmed
	bad := func(err error) (opsTrimmed, error) { return got, fmt.Errorf("read the collector's archive: %w", err) }
	zr, err := gzip.NewReader(r)
	if err != nil {
		return bad(err)
	}
	defer zr.Close()
	o := info.Options
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	// put writes a member. short says that body ended before size: the rest of the member is empty lines.
	put := func(name string, at time.Time, size int64, body io.Reader) (short bool, err error) {
		if err := tw.WriteHeader(&tar.Header{Name: "cluster-dump/" + name, Mode: 0o644, ModTime: at, Size: size}); err != nil {
			return false, err
		}
		n, err := io.CopyN(tw, opsUntilBroken{body}, size)
		if err != io.EOF {
			return false, err
		}
		_, err = io.CopyN(tw, opsNewlines{}, size-n)
		return true, err
	}
	// The collector was stopped in the middle of its archive. What it wrote before is whole.
	const ends = "The collector's archive ends in the middle, so what it would have written last is missing"
	seen, left := map[string]bool{}, map[string]bool{}
	cutLogs, cutSummaries, operators := 0, 0, map[string]bool{}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if got.objects == 0 {
				return bad(err)
			}
			info.Warnings = append(info.Warnings, ends+".")
			break
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := opsArchiveName(h.Name)
		if name == "." || name == "" || strings.HasPrefix(name, "../") || path.IsAbs(name) {
			continue
		}
		parts := strings.Split(name, "/")
		if len(parts) > 1 && parts[0] != "cluster-scope" {
			if len(o.Namespaces) > 0 && !slices.Contains(o.Namespaces, parts[0]) {
				left[parts[0]] = true
				continue
			}
			seen[parts[0]] = true
		}
		if o.NoSummaries && len(parts) == 3 && parts[2] == "summary.txt" {
			cutSummaries++
			continue
		}
		body := bufio.NewReaderSize(tr, 64<<10)
		size := h.Size
		var in io.Reader = body
		switch {
		case name == "errors.txt":
			b, _ := io.ReadAll(io.LimitReader(body, 64<<20)) // the last member: half of it is better than none
			s := scrub(string(b))
			got.firstError = opsFirstError(s)
			in, size = strings.NewReader(s), int64(len(s))
		case o.LogLines > 0 && opsIsLogOfContainer(parts):
			b, cut, _ := opsTail(body, o.LogLines, opsTailMax)
			if cut {
				cutLogs++
			}
			in, size = bytes.NewReader(b), int64(len(b))
		case strings.HasSuffix(name, ".yaml") && len(parts) <= 2:
			head, _ := body.Peek(32 << 10)
			if !bytes.Contains(head, []byte("items: []")) && bytes.Contains(head, []byte("apiVersion:")) {
				got.objects++
				if op := opsOperatorOfFile(parts[len(parts)-1], head); op != "" {
					operators[op] = true
				}
			}
		}
		short, err := put(name, h.ModTime, size, in)
		if err != nil {
			return got, fmt.Errorf("write the capture: %w", err)
		}
		if short {
			info.Warnings = append(info.Warnings, ends+", and "+name+" is cut.")
			break
		}
	}
	for _, op := range []string{"everest", "pg", "pgo", "pxc", "ps", "psmdb", "cnpg"} { // the outermost first
		if operators[op] {
			got.operator = op
			break
		}
	}
	info.Operator = orDefault(info.Operator, got.operator)

	if len(left) > 0 {
		info.Cut = append(info.Cut, fmt.Sprintf("Left out: what the collector wrote of %d other %s.", len(left), plural(len(left), "namespace", "namespaces")))
	}
	for _, n := range o.Namespaces {
		if !seen[n] {
			info.Warnings = append(info.Warnings, "Nothing of the namespace "+n+" is in the capture. Is that its name?")
		}
	}
	if cutSummaries > 0 {
		info.Cut = append(info.Cut, fmt.Sprintf("Left out: %d database %s, as asked. This collector makes them anyway.", cutSummaries, plural(cutSummaries, "summary", "summaries")))
	}
	if cutLogs > 0 {
		info.Cut = append(info.Cut, fmt.Sprintf("%d container %s cut to the last %d lines.", cutLogs, plural(cutLogs, "log was", "logs were"), o.LogLines))
	}

	extra[opsExtraDir+"capture.json"] = opsExtraJSON(info)
	names := make([]string, 0, len(extra))
	for n := range extra {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if _, err := put(n, time.Now(), int64(len(extra[n])), bytes.NewReader(extra[n])); err != nil {
			return got, fmt.Errorf("write the capture: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return got, fmt.Errorf("write the capture: %w", err)
	}
	if err := zw.Close(); err != nil {
		return got, fmt.Errorf("write the capture: %w", err)
	}
	return got, nil
}

// opsUntilBroken ends a stream where it cannot be read any further, so that a failed read and a failed
// write are not taken for each other.
type opsUntilBroken struct{ r io.Reader }

func (u opsUntilBroken) Read(b []byte) (int, error) {
	n, err := u.r.Read(b)
	if err != nil {
		err = io.EOF
	}
	return n, err
}

type opsNewlines struct{}

func (opsNewlines) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = '\n'
	}
	return len(b), nil
}

// opsExtraJSON writes a file of the supplement: indented, so a line of it can be cited.
func opsExtraJSON(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", " ")
	e.Encode(v)
	return b.Bytes()
}

// opsFirstError is the collector's first complaint, on one line.
func opsFirstError(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "\ntime="); i > 0 {
		s = s[:i]
	} else if i := strings.Index(s, "\n\n"); i > 0 {
		s = s[:i]
	}
	return strings.Join(strings.Fields(s), " ")
}

// opsOperatorOfFile is the operator whose clusters a file holds, by its name and its first lines.
func opsOperatorOfFile(file string, head []byte) string {
	stem, _, _ := strings.Cut(strings.TrimSuffix(file, ".yaml"), ".")
	switch stem {
	case "perconaxtradbclusters":
		return "pxc"
	case "perconaservermysqls":
		return "ps"
	case "perconaservermongodbs":
		return "psmdb"
	case "perconapgclusters":
		return "pg"
	case "postgresclusters":
		return "pgo"
	case "databaseclusters":
		return "everest"
	case "clusters":
		if bytes.Contains(head, []byte("postgresql.cnpg.io")) {
			return "cnpg"
		}
	}
	return ""
}

// opsTail reads r to its end and gives its last lines, no more than max bytes of them. cut says
// whether there was more.
func opsTail(r *bufio.Reader, lines, max int) (out []byte, cut bool, err error) {
	var ring [][]byte // the lines held; the first is at from
	from, size := 0, 0
	drop := func() {
		size -= len(ring[from])
		ring[from] = nil
		from++
		cut = true
		if from > 4096 && from > len(ring)/2 {
			ring = append([][]byte(nil), ring[from:]...)
			from = 0
		}
	}
	for {
		l, err := opsReadLine(r, max)
		if len(l) > 0 {
			ring = append(ring, l)
			size += len(l)
			for len(ring)-from > lines || (size > max && len(ring)-from > 1) {
				drop()
			}
		}
		if err == io.EOF {
			return bytes.Join(ring[from:], nil), cut, nil
		}
		if err != nil { // what was read is still worth something
			return bytes.Join(ring[from:], nil), cut, err
		}
	}
}

// opsReadLine reads one line with its end; of one that is longer than max, the start.
func opsReadLine(r *bufio.Reader, max int) ([]byte, error) {
	var l []byte
	for {
		b, err := r.ReadSlice('\n')
		if len(l)+len(b) <= max {
			l = append(l, b...)
		} else if err == nil && len(l) > 0 && l[len(l)-1] != '\n' {
			l = append(l, '\n')
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return l, err
	}
}
