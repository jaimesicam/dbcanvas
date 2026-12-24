package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// corefit.go — which analysis client fits an uploaded core, said before Analyse starts.
//
// A core is best read on the operating system, the release and the CPU architecture of the
// server that wrote it: gdb needs the very program that ran, the libraries it had loaded, and the
// debug packages built with them, and those exist per release and architecture. So the client is
// built from DBCanvas's image of that system. Red Hat Enterprise Linux and its rebuilds have no
// image of ours; Oracle Linux of the same major version stands in for them, because it installs
// the same el8, el9 or el10 packages of the database, so the program and its debug files are the
// same builds. The system's own libraries are other builds there: those are read from the files
// that came with the core. The build ids say in each case whether a file is the right one.
// Where nothing fits (another system, a release without an image, an architecture the Docker host
// cannot run), Analyse is not offered and the page says why and what to do.

// coreFit is what the page says about the analysis client of an uploaded core.
type coreFit struct {
	OK      bool   `json:"ok"`                // a client can be built
	StandIn bool   `json:"standIn,omitempty"` // of a system that stands in for the server's
	Server  string `json:"server,omitempty"`  // the system the server ran on
	Client  string `json:"client,omitempty"`  // the system the client runs
	Text    string `json:"text,omitempty"`    // why it does not fit and what to do, or why it stands in
}

// coreELServers are the systems Oracle Linux of the same major version stands in for.
var coreELServers = map[string]string{
	"rhel": "Red Hat Enterprise Linux", "centos": "CentOS", "almalinux": "AlmaLinux", "rocky": "Rocky Linux",
}

var coreOSNames = map[string]string{
	"oraclelinux": "Oracle Linux", "ol": "Oracle Linux", "ubuntu": "Ubuntu", "debian": "Debian",
	"amzn": "Amazon Linux", "fedora": "Fedora", "sles": "SUSE Linux Enterprise Server", "opensuse-leap": "openSUSE Leap",
}

// coreOSName writes an os-release id and version for people.
func coreOSName(id, ver string) string {
	n := firstNonEmpty(coreELServers[id], coreOSNames[id], id)
	return strings.TrimSpace(n + " " + ver)
}

// coreOSOf maps os-release's ID and VERSION_ID to the OS and version an analysis client is
// deployed as: the same one, or Oracle Linux of the same major version for RHEL and its rebuilds.
// "" for a system there is no image family for.
func coreOSOf(id, ver string) (string, string) {
	id = strings.ToLower(strings.TrimSpace(id))
	ver = strings.TrimSpace(ver)
	major, _, _ := strings.Cut(ver, ".")
	switch id {
	case "ol", "oracle", "oraclelinux", "rhel", "centos", "almalinux", "rocky":
		return "oraclelinux", major
	case "ubuntu":
		return "ubuntu", ver
	case "debian":
		return "debian", major
	}
	return "", ""
}

// coreNormalizeOS replaces a server's system by its client's in a build saved with the server's
// (cores uploaded before Oracle Linux stood in for RHEL's rebuilds name "rocky"). It reports
// whether it changed anything.
func coreNormalizeOS(c *coreCollected) bool {
	if _, ok := coreELServers[c.OS]; !ok {
		return false
	}
	if c.ServerOS == "" {
		c.ServerOS = strings.TrimSpace(c.OS + " " + c.OSVersion)
	}
	c.OS, c.OSVersion = coreOSOf(c.OS, c.OSVersion)
	return true
}

// coreFitOf says whether an analysis client can be built for a core's build, from which system
// and why. images are the systems DBCanvas has images of; hostArch is the Docker host's
// architecture and runs whether it can run another one's containers (nil: not known).
func coreFitOf(c coreCollected, images []PXCImage, hostArch string, runs *bool) coreFit {
	coreNormalizeOS(&c)
	id, ver, _ := strings.Cut(c.ServerOS, " ")
	if id == "" {
		id, ver = c.OS, c.OSVersion
	}
	f := coreFit{Server: coreOSName(id, ver), Client: coreOSName(c.OS, c.OSVersion)}
	const correct = "under \"Correct the build\""
	if c.OS == "" || c.OSVersion == "" {
		f.Client = ""
		if id != "" && c.OS == "" {
			f.Text = fmt.Sprintf("The server ran %s, and DBCanvas has no image of that system to build an analysis client from. "+
				"Read the core on a machine with %s, with the kit under By hand.", f.Server, f.Server)
			return f
		}
		f.Text = "The operating system and release the server ran are not known, and a core is read on the same ones. Say them " + correct + "."
		return f
	}
	if c.Product == "" {
		f.Text = "Which database server wrote this core is not known. Say the product " + correct + "."
		return f
	}
	if have := coreImageReleases(images, c.OS, c.Arch); len(have) > 0 && !have[c.OSVersion] {
		var l []string
		for v := range have {
			l = append(l, v)
		}
		sort.Slice(l, func(i, j int) bool {
			a, _ := strconv.ParseFloat(l[i], 64)
			b, _ := strconv.ParseFloat(l[j], 64)
			return a < b
		})
		f.Text = fmt.Sprintf("The server ran %s, and DBCanvas has images of %s %s only; another release has other libraries and debug packages. "+
			"Read the core on a machine with %s, with the kit under By hand.", f.Server, coreOSName(c.OS, ""), joinAnd(l), f.Server)
		f.Client = ""
		return f
	}
	host := firstNonEmpty(coreArchName(hostArch), hostArch)
	foreign := c.Arch != "" && host != "" && c.Arch != host
	if foreign && runs != nil && !*runs {
		f.Text = fmt.Sprintf("The core is from an %s server, and this Docker host is %s and cannot run %s containers. "+
			"Read it with a DBCanvas on an %s machine, or set up emulation for %s on the Docker host.", c.Arch, host, c.Arch, c.Arch, c.Arch)
		return f
	}
	f.OK = true
	var say []string
	if _, el := coreELServers[id]; el || (id == "amzn" && c.OS == "oraclelinux") {
		f.StandIn = true
		say = append(say, fmt.Sprintf("%s stands in for %s: DBCanvas has no image of that one, and both take the same el%s packages of the server, "+
			"so the program and its debug files are the same builds. The system's own libraries are read from the files that came with the core. "+
			"The build ids decide.", f.Client, f.Server, c.OSVersion))
	}
	if foreign {
		say = append(say, fmt.Sprintf("The core is %s and this Docker host is %s: the client runs emulated, and gdb is several times slower.", c.Arch, host))
	}
	f.Text = strings.Join(say, " ")
	return f
}

// coreImageReleases are the releases of a system there are images of, for one architecture (for
// any when the list has none of it).
func coreImageReleases(images []PXCImage, os, arch string) map[string]bool {
	all, own := map[string]bool{}, map[string]bool{}
	for _, im := range images {
		if im.OS != os {
			continue
		}
		all[im.OSVersion] = true
		if im.Arch == arch || im.Arch == "" {
			own[im.OSVersion] = true
		}
	}
	if len(own) > 0 {
		return own
	}
	return all
}

// coreSystem is one choice of the page's OS list: what the server ran, and its releases a client
// can be built for.
type coreSystem struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Versions []string `json:"versions"`
}

// coreSystems is that list, from the images DBCanvas has.
func coreSystems(images []PXCImage) []coreSystem {
	out := []coreSystem{}
	for _, s := range []struct{ id, label, image string }{
		{"oraclelinux", "Oracle Linux", "oraclelinux"},
		{"rhel", "RHEL, Rocky Linux, AlmaLinux, CentOS Stream", "oraclelinux"},
		{"ubuntu", "Ubuntu", "ubuntu"},
		{"debian", "Debian", "debian"},
	} {
		have := coreImageReleases(images, s.image, "")
		if len(have) == 0 {
			continue
		}
		var l []string
		for v := range have {
			l = append(l, v)
		}
		sort.Slice(l, func(i, j int) bool {
			a, _ := strconv.ParseFloat(l[i], 64)
			b, _ := strconv.ParseFloat(l[j], 64)
			return a > b
		})
		out = append(out, coreSystem{ID: s.id, Label: s.label, Versions: l})
	}
	return out
}

// ---------------------------------------------------------------- the Docker host

// coreForeignScript prints the machine numbers (ELF e_machine, the low byte in hex) the kernel has
// a translator registered for, whatever it is called (qemu-x86_64, rosetta). It looks from a
// container: DBCanvas may not run on the Docker host itself. Nothing is changed there.
const coreForeignScript = `d=/tmp/binfmt; mkdir -p "$d"; mount -t binfmt_misc none "$d" 2>/dev/null || exit 3
for f in "$d"/*; do
  [ "$(head -1 "$f" 2>/dev/null)" = enabled ] || continue
  sed -n 's/^magic 7f454c46.\{28\}\(..\)00.*/@@ARCH \1/p' "$f"
done
umount "$d"; exit 0`

var coreMachineArch = map[string]string{"3e": "amd64", "b7": "arm64"}

// coreHostFacts is what a client can run on: the Docker host's architecture, and the others it has
// a translator for (nil: could not be told).
type coreHostFacts struct {
	arch string
	runs map[string]bool
	at   time.Time
}

var (
	coreHostMu   sync.Mutex
	coreHostSeen *coreHostFacts
)

// coreHostLook asks the Docker host for its architecture, and, for a core of another one, which
// it can translate. The answer is kept: for good once that core's is among them, for two minutes
// otherwise (a translator can be added). A var so tests can answer.
var coreHostLook = func(ctx context.Context, a *App, arch string) coreHostFacts {
	if a == nil || a.docker == nil {
		return coreHostFacts{}
	}
	coreHostMu.Lock()
	defer coreHostMu.Unlock()
	if f := coreHostSeen; f != nil && (f.runs[arch] || time.Since(f.at) < 2*time.Minute) && (f.arch == arch || f.runs != nil) {
		return *f
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	f := coreHostFacts{at: time.Now(), arch: coreArchName(a.docker.HostArch(ctx))}
	if f.arch != "" && arch != "" && arch != f.arch {
		f.runs = coreForeignArches(ctx, a.docker)
	}
	if f.arch != "" {
		coreHostSeen = &f
	}
	return f
}

// coreForeignArches runs coreForeignScript in a short-lived container.
func coreForeignArches(ctx context.Context, eng Engine) map[string]bool {
	cid, err := eng.ContainerCreate(ctx, ContainerSpec{Name: helperName("coreplatforms", time.Now().UnixNano()), Image: intranetImage(""),
		Cmd: []string{"sleep", "60"}, NoRestart: true, Privileged: true})
	if err != nil {
		return nil
	}
	defer eng.ContainerRemove(context.WithoutCancel(ctx), cid)
	if eng.ContainerStart(ctx, cid) != nil {
		return nil
	}
	res, err := eng.Exec(ctx, cid, []string{"sh", "-c", coreForeignScript}, nil)
	if err != nil || res.Code != 0 {
		return nil
	}
	return parseCoreForeign(res.Stdout)
}

func parseCoreForeign(out string) map[string]bool {
	runs := map[string]bool{}
	for _, m := range coreParseAt(out)["ARCH"] {
		if n := coreMachineArch[m]; n != "" {
			runs[n] = true
		}
	}
	return runs
}

// coreFitNow is a build's fit on this installation.
func (a *App) coreFitNow(ctx context.Context, c coreCollected) coreFit {
	h := coreHostLook(ctx, a, c.Arch)
	var runs *bool
	if h.runs != nil {
		b := h.runs[c.Arch]
		runs = &b
	}
	return coreFitOf(c, loadImagesCatalog(), h.arch, runs)
}
