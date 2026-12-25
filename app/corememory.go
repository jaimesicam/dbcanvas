package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// corememory.go — how much memory an analysis client gets (corehelper.go), and changing it.
//
//   - Settings > Administration > Memory for core dump analysis: Automatic, or a number of GB for
//     every client. CORE_CLIENT_MEMORY_GB, when set, is used instead, as an environment value is
//     everywhere else.
//   - Never more than the Docker host's memory minus 2 GB, whoever asked.
//   - A change reaches the clients that exist. More memory is given at once, also under an open
//     gdb session. Less waits until nothing runs on the client (coreHelperReaper looks again every
//     few minutes): a limit below what gdb holds would have the kernel stop it.

const (
	settingCoreClientMemoryGB = "coreClientMemoryGB" // 0 = automatic

	minCoreClientMemoryGB = 2
	maxCoreClientMemoryGB = 1024

	coreMemDefaultGB = 4 // products whose debug files are small, or not used
	coreMemServerGB  = 8 // MySQL, PXC, MongoDB
	// A gdb session with a large MySQL core open and a reader's gdb beside it need more than 8 GB
	// together. Where the Docker host has room, MySQL and PXC clients get 12.
	coreMemLargeGB = 12
	// A Docker host sized 24 GB reports a little less, what its kernel keeps.
	coreMemLargeHostGB = 23
)

// clampCoreClientMemoryGB: 0 or less is automatic, anything else is kept between the limits.
func clampCoreClientMemoryGB(n int) int {
	switch {
	case n <= 0:
		return 0
	case n < minCoreClientMemoryGB:
		return minCoreClientMemoryGB
	case n > maxCoreClientMemoryGB:
		return maxCoreClientMemoryGB
	}
	return n
}

// coreClientMemorySetting is the stored setting in GB, 0 for automatic.
func (a *App) coreClientMemorySetting() int {
	if a == nil || a.store == nil {
		return 0
	}
	v, err := a.store.AppSetting(settingCoreClientMemoryGB)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0
	}
	return clampCoreClientMemoryGB(n)
}

// coreClientMemoryEnvGB is CORE_CLIENT_MEMORY_GB, 0 when it is not set to a number above 0.
func coreClientMemoryEnvGB() float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(envOr(coreHelperMemEnv, "")), 64)
	if err != nil || v <= 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0
	}
	return v
}

// coreMemoryMaxGB is the most a client may have on a Docker host with hostBytes; 0 = not known.
func coreMemoryMaxGB(hostBytes int64) float64 {
	if hostBytes <= 0 {
		return 0
	}
	host := float64(hostBytes) / (1 << 30)
	if host-2 < 1 {
		return host / 2
	}
	return host - 2
}

// coreMemoryAutoGB is what Automatic gives a product's client.
func coreMemoryAutoGB(product string, hostBytes int64) float64 {
	want := float64(coreMemDefaultGB)
	switch {
	case gdbMySQLFamily(product) && float64(hostBytes)/(1<<30) >= coreMemLargeHostGB:
		want = coreMemLargeGB
	case gdbMySQLFamily(product) || product == "psmdb":
		want = coreMemServerGB
	}
	if max := coreMemoryMaxGB(hostBytes); max > 0 && want > max {
		want = max
	}
	return want
}

// coreHelperMemory is the memory limit a client gets with this setting (0 = automatic), and a
// warning when MySQL's debug files will not fit (lab 17.5, 17.6: each gdb used 2.5–5.8 GB; one was
// killed at 2 GB).
func coreHelperMemory(product string, hostBytes int64, setting int) (mb int, warn string) {
	chosen := coreClientMemoryEnvGB()
	if chosen == 0 {
		chosen = float64(setting)
	}
	want, max := chosen, coreMemoryMaxGB(hostBytes)
	if want <= 0 {
		want = coreMemoryAutoGB(product, hostBytes)
	}
	if max > 0 && want > max {
		want = max
	}
	mb = int(want * 1024)
	if hostBytes > 0 && gdbMySQLFamily(product) && want < coreMySQLMinMemGB {
		why := fmt.Sprintf("the analysis client is set to %.1f GB of memory", want)
		if chosen <= 0 || chosen > max {
			why = fmt.Sprintf("the Docker host has %.1f GB of memory, so the analysis client gets %.1f GB", float64(hostBytes)/(1<<30), want)
		}
		warn = why + fmt.Sprintf("; gdb with MySQL's debug files needs about %d GB (2.5–5.8 GB each in the lab). "+
			"Readers that need only symbols are safe; the others may be killed", coreMySQLMinMemGB)
	}
	return mb, warn
}

// coreClientMemoryInfo is GET /api/gdb/memory: what the settings page says beside the setting.
type coreClientMemoryInfo struct {
	SettingGB int     `json:"settingGB"` // 0 = automatic
	EnvGB     float64 `json:"envGB"`     // CORE_CLIENT_MEMORY_GB, used instead of the setting; 0 = not set
	HostGB    float64 `json:"hostGB"`    // the Docker host's memory; 0 = not known
	MaxGB     float64 `json:"maxGB"`     // the most a client gets there; 0 = not known
	// What Automatic gives on this Docker host.
	Auto struct {
		MySQL   float64 `json:"mysql"` // Percona Server, PXC, MySQL, MariaDB
		MongoDB float64 `json:"mongodb"`
		Other   float64 `json:"other"`
	} `json:"auto"`
	LowGB   int `json:"lowGB"`   // below this, MySQL's debug files may not fit
	Waiting int `json:"waiting"` // clients whose memory is lowered once nothing runs on them
}

// GET /api/gdb/memory. Its own endpoint, because it asks Docker: the settings are read by every
// page, which must not wait for a Docker that does not answer.
func (a *App) handleCoreClientMemory(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	_, host := coreHelperEng(a).HostResources(ctx)
	round := func(gb float64) float64 { return math.Floor(gb*10) / 10 }
	in := coreClientMemoryInfo{SettingGB: a.coreClientMemorySetting(), EnvGB: coreClientMemoryEnvGB(),
		HostGB: round(float64(host) / (1 << 30)), MaxGB: round(coreMemoryMaxGB(host)), LowGB: coreMySQLMinMemGB}
	in.Auto.MySQL = round(coreMemoryAutoGB("ps", host))
	in.Auto.MongoDB = round(coreMemoryAutoGB("psmdb", host))
	in.Auto.Other = round(coreMemoryAutoGB("ppg", host))
	for _, h := range coreHelpers.all() {
		if h.ContainerID == "" || h.State != "ready" || host <= 0 {
			continue
		}
		if mb, _ := coreHelperMemory(h.Key.Product, host, in.SettingGB); mb < h.MemoryMB {
			in.Waiting++
		}
	}
	writeJSON(w, http.StatusOK, in)
}

var coreMemoryDetail = regexp.MustCompile(`, [0-9.]+ GB of memory`)

// coreHelperQuiet: nothing runs gdb on the client, so its memory may be lowered.
func (a *App) coreHelperQuiet(h coreHelper) bool {
	if a.coreHelperBusy(h) {
		return false
	}
	if v, ok := a.gdbSessions.Load(h.key()); ok {
		s := v.(*gdbSession)
		s.mu.Lock()
		open := s.cli != nil || s.status == "loading"
		s.mu.Unlock()
		return !open
	}
	return true
}

// coreHelpersResize gives every built client the memory the setting asks for now. It returns how
// many were changed and how many wait to be lowered.
func (a *App) coreHelpersResize(ctx context.Context) (changed, waiting int) {
	var eng Engine
	var host int64
	setting := a.coreClientMemorySetting()
	for _, h := range coreHelpers.all() {
		if h.ContainerID == "" || h.State != "ready" || h.MemoryMB <= 0 {
			continue
		}
		if eng == nil {
			eng = coreHelperEng(a)
			ctx = withEngine(ctx, eng)
			if _, host = eng.HostResources(ctx); host <= 0 {
				return 0, 0 // the Docker host does not answer: the next pass tries again
			}
		}
		mb, warn := coreHelperMemory(h.Key.Product, host, setting)
		if mb == h.MemoryMB {
			continue
		}
		if mb < h.MemoryMB && !a.coreHelperQuiet(h) {
			waiting++
			continue
		}
		if err := eng.ContainerUpdate(ctx, h.ContainerID, 0, int64(mb)<<20); err != nil {
			log.Printf("core dump: change the memory of %s to %d MB: %v", h.Container, mb, err)
			waiting++
			continue
		}
		cid := h.ContainerID
		coreHelpers.update(h.StackID, h.NodeID, false, func(h *coreHelper) {
			if h.ContainerID != cid {
				return // built again meanwhile, with the setting as it is
			}
			h.MemoryMB = mb
			h.Step.Detail = coreMemoryDetail.ReplaceAllString(h.Step.Detail, fmt.Sprintf(", %.1f GB of memory", float64(mb)/1024))
			var keep []string
			for _, w := range h.Warnings {
				if !strings.Contains(w, "gdb with MySQL's debug files needs about") {
					keep = append(keep, w)
				}
			}
			if warn != "" {
				keep = append(keep, warn)
			}
			h.Warnings = keep
		})
		changed++
	}
	return changed, waiting
}

// coreClientMemoryMB is the limit of the hidden client a target is, 0 for any other node.
func coreClientMemoryMB(tgt gdbTarget) int {
	if !tgt.Hidden {
		return 0
	}
	h, ok := coreHelpers.get(tgt.StackID, tgt.NodeID)
	if !ok {
		return 0
	}
	return h.MemoryMB
}

// coreReaderVMemGB is the address-space cap of a reader's gdb on this client: 0 for the usual one
// (coreGDBVMemGB), more on a client with more memory than that, unless CORE_GDB_VMEM_GB says.
func coreReaderVMemGB(tgt gdbTarget) int {
	if strings.TrimSpace(envOr(coreGDBVMemEnv, "")) != "" {
		return 0
	}
	if gb := int(math.Ceil(float64(coreClientMemoryMB(tgt)) / 1024)); gb > coreGDBVMemDef {
		return gb
	}
	return 0
}

// coreMemoryAdvice is what to do about a gdb the kernel stopped for want of memory.
func coreMemoryAdvice(tgt gdbTarget) string {
	if !tgt.Hidden {
		return "give the node more memory"
	}
	if coreClientMemoryEnvGB() > 0 {
		return "raise " + coreHelperMemEnv + ", which sets the memory of analysis clients here"
	}
	return "raise Memory for core dump analysis in Settings, Administration"
}

// coreMemoryHas is " (it has 8 GB)" for a hidden client, "" when the limit is not known.
func coreMemoryHas(tgt gdbTarget) string {
	mb := coreClientMemoryMB(tgt)
	if mb <= 0 {
		return ""
	}
	return " (it has " + strings.TrimSuffix(fmt.Sprintf("%.1f", float64(mb)/1024), ".0") + " GB)"
}

// coreReaderOOM says that a reader's gdb ended for want of memory, or "" when it did not: stopped
// by the kernel (exit 137), or at the cap on its address space.
func coreReaderOOM(tgt gdbTarget, res ExecResult, vmemKB string) string {
	if res.Code == 128+9 {
		what := "the node"
		if tgt.Hidden {
			what = "the analysis client"
		}
		return what + " ran out of memory" + coreMemoryHas(tgt) + " and gdb was stopped: " + coreMemoryAdvice(tgt) + ", then run it again"
	}
	if res.Code != 0 && strings.Contains(res.Stderr, "virtual memory exhausted") {
		cap := ""
		if kb, err := strconv.Atoi(vmemKB); err == nil {
			cap = fmt.Sprintf(" of %d GB", kb>>20)
		}
		return "gdb reached its memory cap" + cap + " (" + coreGDBVMemEnv + ")"
	}
	return ""
}

// coreOOMMark starts the line coreRunBatch adds to a gdb's output when it ended for want of memory.
const coreOOMMark = "@@DBC_OOM "

func coreOOMWhy(out string) string {
	for _, ln := range strings.Split(out, "\n") {
		if w, ok := strings.CutPrefix(ln, coreOOMMark); ok {
			return strings.TrimSpace(w)
		}
	}
	return ""
}
