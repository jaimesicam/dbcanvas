package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// opsproblem_mem.go: how much memory the database was told to take, read beside the container's limit.

// opsMemSet is a database's largest memory setting, and where it was read.
type opsMemSet struct {
	Name  string // innodb_buffer_pool_size
	Word  string // "buffer pool"
	Bytes int64
	Path  string // in the custom resource, "" when it is not set there
	Text  bool   // Path is a block of configuration, not the value alone
	Auto  bool   // the operator worked it out from the limit
	Cites []opsCite
}

var (
	opsPoolRe  = regexp.MustCompile(`(?im)^\s*(?:loose[-_])?innodb[-_]buffer[-_]pool[-_]size\s*[=:]\s*["']?([0-9.]+)\s*([KMGT]?)i?B?["']?\s*(?:#.*)?$`)
	opsCacheRe = regexp.MustCompile(`(?m)^\s*"?cacheSizeGB"?\s*:\s*([0-9.]+)`)
	opsArgRe   = regexp.MustCompile(`--wiredTigerCacheSizeGB=([0-9.]+)`)
	opsInitRe  = regexp.MustCompile(`Initializing buffer pool, total size = ([0-9.]+)([KMGT])`)
	opsSharRe  = regexp.MustCompile(`(?m)^\s*"?shared_buffers"?\s*[=:]\s*["']?([0-9.]+)\s*(kB|MB|GB|TB)?["']?`)
	opsPGUnit  = map[string]float64{"": 8192, "kB": 1 << 10, "MB": 1 << 20, "GB": 1 << 30, "TB": 1 << 40}
	opsMyUnit  = map[string]float64{"": 1, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}
)

func opsScaled(num string, unit float64) int64 {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	return int64(f * unit)
}

// memory reads the setting of the database container of a pod, nil when the capture does not have it.
func (b *opsBuild) memory(p *whyPod) *opsMemSet {
	db, ok := k8sDBPodOf(p.it)
	if !ok {
		return nil
	}
	c, o, cr := b.c, b.obj(p), b.top(b.obj(p))
	part := b.partOf(cr, p)
	m := &opsMemSet{}
	read := func(text string) int64 { return 0 }
	switch db.kind {
	case "pxc", "mysql":
		m.Name, m.Word = "innodb_buffer_pool_size", "buffer pool"
		read = func(t string) int64 {
			if x := opsPoolRe.FindAllStringSubmatch(t, -1); x != nil { // the last one wins, as in my.cnf
				l := x[len(x)-1]
				return opsScaled(l[1], opsMyUnit[strings.ToUpper(l[2])])
			}
			return 0
		}
	case "mongo", "config":
		m.Name, m.Word = "cacheSizeGB", "WiredTiger cache"
		read = func(t string) int64 {
			if x := opsCacheRe.FindStringSubmatch(t); x != nil {
				return opsScaled(x[1], 1<<30)
			}
			return 0
		}
		for i, a := range opsArgs(o, "mongod") {
			if x := opsArgRe.FindStringSubmatch(a); x != nil {
				m.Bytes, m.Name, m.Auto = opsScaled(x[1], 1<<30), "--wiredTigerCacheSizeGB", true
				m.Cites = append(m.Cites, c.Cite(o, fmt.Sprintf("spec.containers[name=mongod].args[%d]", i), "mongod is started with a cache of "+x[1]+" GB"))
			}
		}
	case "pg":
		m.Name, m.Word = "shared_buffers", "shared buffers"
		read = func(t string) int64 {
			if x := opsSharRe.FindStringSubmatch(t); x != nil {
				return opsScaled(x[1], opsPGUnit[x[2]])
			}
			return 0
		}
	default:
		return nil
	}
	take := func(n int64, cite opsCite) bool {
		if n <= 0 {
			return false
		}
		if m.Bytes == 0 {
			m.Bytes = n
		}
		m.Cites = append(m.Cites, cite)
		return true
	}
	// 1. The custom resource, nearest to the person who wrote it.
	for i := 0; cr != nil && i < 1; i++ {
		if db.kind == "pg" {
			for _, at := range opsFindKey(cr, "shared_buffers") {
				if take(read("shared_buffers = "+cr.Str(at)), c.Cite(cr, at, "shared_buffers is "+cr.Str(at))) {
					m.Path = at
				}
			}
			break
		}
		for _, at := range []string{part + ".configuration", part + ".config", "spec.engine.config"} {
			if t := cr.Str(at); t != "" && part != "" {
				if n := read(t); n > 0 {
					take(n, b.citeIn(cr, at, m, "the custom resource sets it to "+whyBytes(n)))
					m.Path, m.Text = at, true
					break
				}
			}
		}
	}
	// 2. What the pod mounts, the operator's own guess last.
	var auto []*opsObj
	for _, cm := range c.To(o, edgeUses) {
		if cm.Kind != "ConfigMap" {
			continue
		}
		if strings.HasPrefix(cm.Metadata.Name, "auto-") {
			auto = append(auto, cm)
			continue
		}
		b.takeMap(cm, m, read, take)
	}
	for _, cm := range auto {
		if m.Bytes == 0 && b.takeMap(cm, m, read, take) {
			m.Auto = true
		}
	}
	// 3. The server's own word: the size it began to make.
	for _, t := range b.logFiles(p, map[string]string{"pxc": "pxc", "mysql": "mysql"}[db.kind]) {
		if t.All && len(c.Files[t.File]) > 8<<20 {
			continue
		}
		l := c.Text(t.File)
		for i := l.Len() - 1; i >= 0; i-- {
			if x := opsInitRe.FindStringSubmatch(l.Raw(i)); x != nil {
				if n := opsScaled(x[1], opsMyUnit[x[2]]); m.Bytes == 0 || n == m.Bytes {
					take(n, c.CiteLine(t.File, i+1, x[0], "the server began to make a buffer pool of "+whyBytes(n)))
				}
				break
			}
		}
		break
	}
	if m.Bytes == 0 {
		return nil
	}
	return m
}

func (b *opsBuild) takeMap(cm *opsObj, m *opsMemSet, read func(string) int64, take func(int64, opsCite) bool) bool {
	data, _ := cm.Get("data").(map[string]any)
	for _, k := range whySortedKeys(data) {
		t, _ := data[k].(string)
		if n := read(t); n > 0 {
			ct := b.citeIn(cm, "data", m, "ConfigMap "+cm.Metadata.Name+" has "+whyBytes(n))
			return take(n, ct)
		}
	}
	return false
}

// citeIn cites the line of a setting inside a block of text of an object.
func (b *opsBuild) citeIn(o *opsObj, at string, m *opsMemSet, claim string) opsCite {
	c := b.c
	ct := c.Cite(o, at, claim)
	l := c.Lines(o.File)
	for n := max(1, ct.Line); n <= min(o.End, len(l)); n++ {
		if s := strings.ReplaceAll(l[n-1], "-", "_"); strings.Contains(s, m.Name) && !strings.Contains(l[n-1], "last-applied") && !strings.HasPrefix(strings.TrimSpace(l[n-1]), "{") {
			x := c.CiteLine(o.File, n, strings.TrimSpace(l[n-1]), claim)
			x.Obj, x.Path = ct.Obj, at
			return x
		}
	}
	return ct
}

func opsArgs(o *opsObj, cont string) (out []string) {
	for _, k := range []string{"args", "command"} {
		l, _ := o.Get("spec.containers[name=" + cont + "]." + k).([]any)
		for _, a := range l {
			out = append(out, opsText1(a))
		}
		if len(out) > 0 {
			return out // a citation counts within one list
		}
	}
	return out
}

// opsOOMShare is the part of a limit a database may be told to take for itself: connections, sorts,
// the page tables and the rest need room beside it.
const opsOOMShare = 0.75
