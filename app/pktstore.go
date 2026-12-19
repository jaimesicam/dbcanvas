package main

// pktstore.go — captures kept on disk.
//
// A capture used to live in memory only, twelve at most, gone at the next restart. A
// capture of several nodes is worth more than that: it was set up with care, may have
// waited for an hour for one event, and is what an investigation points at. So a
// finished capture is written to the data folder — its record as JSON and each tap's
// file as it came off the node — and the decode is rebuilt from the files when the
// capture is opened again. Only the newest few stay decoded in memory.
//
//	~/.dbcanvas/packets/<id>/capture.json   the record the page shows (taps, hosts, summary)
//	~/.dbcanvas/packets/<id>/t1.pcap …      one file per tap, untouched
//	~/.dbcanvas/packets/<id>/raw.pcap       an uploaded single file
//	~/.dbcanvas/packets/<id>/log.json       a server log uploaded with it
//
// The folder is bounded by count and by size; the oldest captures go first.

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

const (
	// pktStoreKeep is how many captures are kept on disk.
	pktStoreKeep = 100
	// pktStoreBytes bounds the folder: about ten captures at the size ceiling.
	pktStoreBytes = 2 << 30
)

var pktStoreOnce sync.Once

// pktStoreDir is the folder captures are kept in, "" when there is no data folder.
func pktStoreDir() string {
	d, err := dataDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "packets")
}

// pktSave writes a finished capture to disk. It runs after the capture is ready, off
// the request path; a failure is logged and leaves the capture in memory as before.
func pktSave(c *pktCapture) {
	root := pktStoreDir()
	if root == "" || !pktSafeName.MatchString(c.ID) {
		return
	}
	dir := filepath.Join(root, c.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("packets: keep capture %s: %v", c.ID, err)
		return
	}
	c.mu.Lock()
	type file struct {
		name string
		data []byte
	}
	var files []file
	if len(c.Taps) > 0 {
		for _, t := range c.Taps {
			if t.raw != nil {
				files = append(files, file{t.ID + ".pcap", t.raw})
			}
		}
	} else if c.raw != nil {
		files = append(files, file{"raw.pcap", c.raw})
	}
	logEntries := c.logEntries
	c.Stored = true
	c.mu.Unlock()
	for _, f := range files {
		if err := pktWriteAtomic(filepath.Join(dir, f.name), f.data); err != nil {
			log.Printf("packets: keep capture %s: %v", c.ID, err)
			os.RemoveAll(dir)
			c.mu.Lock()
			c.Stored = false
			c.mu.Unlock()
			return
		}
	}
	if len(logEntries) > 0 {
		if b, err := json.Marshal(logEntries); err == nil {
			pktWriteAtomic(filepath.Join(dir, "log.json"), b)
		}
	}
	pub := c.public()
	b, err := json.Marshal(pub)
	if err == nil {
		err = pktWriteAtomic(filepath.Join(dir, "capture.json"), b)
	}
	if err != nil {
		log.Printf("packets: keep capture %s: %v", c.ID, err)
	}
	pktStorePrune(root)
}

// pktWriteAtomic writes a kept file whole or not at all: a capture is saved from the
// background while it may be reopened, and a reader must never see half a pcap.
func pktWriteAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err = f.Write(b); err == nil {
		err = f.Chmod(0o600)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// pktStorePrune removes the oldest captures beyond the count and size bounds.
func pktStorePrune(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type stored struct {
		id    string
		mod   int64
		bytes int64
	}
	var all []stored
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var size, mod int64
		files, _ := os.ReadDir(filepath.Join(root, e.Name()))
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				size += info.Size()
				if m := info.ModTime().UnixNano(); m > mod {
					mod = m
				}
			}
		}
		all = append(all, stored{e.Name(), mod, size})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod > all[j].mod })
	var total int64
	for i, s := range all {
		total += s.bytes
		if i >= pktStoreKeep || (i > 0 && total > pktStoreBytes) {
			os.RemoveAll(filepath.Join(root, s.id))
			pktCaptures.Lock()
			delete(pktCaptures.m, s.id)
			pktCaptures.Unlock()
		}
	}
}

// pktStoreLoad reads the kept captures' records into the registry, once per process.
// Their decodes are rebuilt when they are opened.
func pktStoreLoad() {
	pktStoreOnce.Do(func() {
		root := pktStoreDir()
		if root == "" {
			return
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		var loaded []*pktCapture
		for _, e := range entries {
			if !e.IsDir() || !pktSafeName.MatchString(e.Name()) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(root, e.Name(), "capture.json"))
			if err != nil {
				continue
			}
			c := pktStoredCapture(b)
			if c == nil || c.ID != e.Name() {
				continue
			}
			if c.State != "ready" {
				// A capture that was running when the app stopped cannot be finished.
				continue
			}
			loaded = append(loaded, c)
		}
		sort.Slice(loaded, func(i, j int) bool { return loaded[i].Start < loaded[j].Start })
		pktCaptures.Lock()
		defer pktCaptures.Unlock()
		var order []string
		for _, c := range loaded {
			if _, dup := pktCaptures.m[c.ID]; !dup {
				pktCaptures.m[c.ID] = c
				order = append(order, c.ID)
			}
		}
		pktCaptures.order = append(order, pktCaptures.order...)
	})
}

// pktRehydrate rebuilds a kept capture's decode from its files.
func pktRehydrate(c *pktCapture) error {
	dir := filepath.Join(pktStoreDir(), c.ID)
	c.mu.Lock()
	taps := c.Taps
	hostsList := c.Hosts
	engine, port := c.Engine, c.Port
	c.mu.Unlock()
	if len(taps) == 0 {
		raw, err := os.ReadFile(filepath.Join(dir, "raw.pcap"))
		if err != nil {
			return fmt.Errorf("the capture's file is gone from %s", dir)
		}
		d, err := pktDecode(raw, pktDecodeOpts{ServerPort: port, Engine: engine})
		if err != nil {
			return err
		}
		var logs []pktLogEntry
		if b, err := os.ReadFile(filepath.Join(dir, "log.json")); err == nil {
			json.Unmarshal(b, &logs)
		}
		c.mu.Lock()
		c.raw, c.decoded, c.logEntries = raw, d, logs
		c.mu.Unlock()
		return nil
	}
	hosts := map[string]pktHost{}
	for _, h := range hostsList {
		if h.Name != "" {
			hosts[h.IP] = h
		}
	}
	var ready []*pktTap
	for _, t := range taps {
		raw, err := os.ReadFile(filepath.Join(dir, t.ID+".pcap"))
		if err != nil {
			continue
		}
		opts := pktDecodeOpts{ServerPort: t.Port, PortRoles: t.Ports, Engine: t.Engine, NoDefault: t.Engine == ""}
		if t.Source == "upload" {
			opts = pktDecodeOpts{PortRoles: pktKnownPortRoles(), Engine: engine, NoDefault: true, MaxPackets: pktMaxPackets / len(taps)}
		}
		d, err := pktDecode(raw, opts)
		if err != nil {
			continue
		}
		t.raw, t.decoded = raw, d
		ready = append(ready, t)
	}
	if len(ready) == 0 {
		return fmt.Errorf("the capture's files are gone from %s", dir)
	}
	d := pktMerge(ready, hosts)
	c.mu.Lock()
	c.decoded = d
	if len(ready) == 1 {
		c.raw = ready[0].raw
	}
	c.mu.Unlock()
	return nil
}

// handlePktDelete removes a capture from memory and from disk.
func (a *App) handlePktDelete(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	c.mu.Lock()
	running := c.State == "capturing" || c.State == "decoding"
	c.mu.Unlock()
	if running {
		writeErr(w, http.StatusConflict, "the capture is still running: stop it first")
		return
	}
	pktCaptures.Lock()
	delete(pktCaptures.m, c.ID)
	for i, id := range pktCaptures.order {
		if id == c.ID {
			pktCaptures.order = append(pktCaptures.order[:i], pktCaptures.order[i+1:]...)
			break
		}
	}
	pktCaptures.Unlock()
	if root := pktStoreDir(); root != "" && pktSafeName.MatchString(c.ID) {
		os.RemoveAll(filepath.Join(root, c.ID))
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": c.ID})
}

// pktStoredCapture reads a kept capture's capture.json.
func pktStoredCapture(b []byte) *pktCapture {
	c := &pktCapture{}
	if json.Unmarshal(b, c) != nil {
		return nil
	}
	c.mu = &sync.Mutex{}
	c.Stored = true
	// What started it, without its password (pktaction.go keeps Request that way): enough
	// for Try it and Capture again after a restart, which ask for the password again.
	if c.Request != nil {
		c.start = *c.Request
	}
	return c
}
