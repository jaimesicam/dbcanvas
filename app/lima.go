package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// lima.go — the Lima engine: nodes as virtual machines instead of containers.
//
// It implements Engine (engine.go) by driving the `limactl` command, and ssh for everything
// that runs inside a VM (lima_ssh.go). A node becomes one Lima instance, made from Lima's own
// template for the node's OS (oraclelinux-9, ubuntu-24.04, …), in plain mode: no shared folders,
// no port forwarding to the host and no containerd. On macOS the VM runs on Apple's
// Virtualization framework, on Linux on QEMU with KVM; a VM of the other architecture runs on
// QEMU under emulation.
//
// Lima keeps its instances under its own folder (LimaHome, by default <data folder>/lima, see
// limaHomeFor), apart from the user's own Lima instances in ~/.lima. Every instance is named "dbc-" plus a hash of
// the node's container name — Lima keeps Unix sockets in the instance folder, and their paths
// must stay short — and the folder holds dbcanvas.json with the container name, so lookups by
// name work as they do on Docker. The instance name is the "container id" everywhere the Engine
// returns or takes one.
//
// Only nodes built on the dbcanvas-systemd OS images can run as a VM: the OS and architecture
// are read from the image tag, and the VM is brought to the same baseline the image has.

// limaMinVersion is the oldest limactl this engine drives: `template:` references and the
// plain mode it relies on are both there from 2.0.
var limaMinVersion = [3]int{2, 0, 0}

// limaPrefix starts every instance name this engine creates.
const limaPrefix = "dbc-"

// Lima is an Engine backed by limactl.
type Lima struct {
	limactl string // path to limactl
	ssh     string // path to ssh
	home    string // LIMA_HOME for every limactl call
	version string // limactl's version, for doctor

	createMu sync.Mutex // one `limactl create` at a time: parallel nodes share image downloads
	// portGuard pins and records the host ports a node publishes, as for a container
	// (App.guardPublish); nil leaves them as given.
	portGuard func(context.Context, *ContainerSpec) error
	terms     sync.Map // execID → *limaTerm, for ResizeExec; "ssh/"+id → limaSSHInfo
}

// limaMeta is what dbcanvas keeps in each instance's folder (dbcanvas.json).
type limaMeta struct {
	Name     string `json:"name"`     // the node's container name
	Hostname string `json:"hostname"` // the node's hostname
	OS       string `json:"os"`       // oraclelinux, ubuntu, debian
	Version  string `json:"version"`  // 9, 24.04, …
	Arch     string `json:"arch"`     // amd64, arm64
	Network  string `json:"network,omitempty"`
	IP       string `json:"ip,omitempty"`      // the node's address on Network
	SELinux  string `json:"selinux,omitempty"` // enforcing or permissive, on an OS with SELinux
	// DatabaseCores: the node is a database server, whose crash cores the VM keeps (limaDatabaseCores).
	DatabaseCores bool `json:"databaseCores,omitempty"`
	// Ports are the node's published ports, guest port → host port, which Lima forwards from
	// BindIP on the host, as Docker publishes a container's.
	Ports  map[int]int `json:"ports,omitempty"`
	BindIP string      `json:"bindIp,omitempty"`
}

// limaWindowsWhy is why there are no VM nodes on Windows: Lima runs on Linux and macOS.
const limaWindowsWhy = "VM nodes are not available on Windows"

// NewLima returns a Lima engine when limactl and ssh are installed and limactl is new enough,
// else nil and the reason (doctor shows it). home is Lima's folder for dbcanvas's instances.
func NewLima(home string) (*Lima, string) {
	if runtime.GOOS == "windows" {
		return nil, limaWindowsWhy
	}
	lc, err := exec.LookPath("limactl")
	if err != nil {
		return nil, "limactl is not installed (https://lima-vm.io)"
	}
	sh, err := exec.LookPath("ssh")
	if err != nil {
		return nil, "ssh is not installed"
	}
	out, err := exec.Command(lc, "--version").Output()
	if err != nil {
		return nil, fmt.Sprintf("limactl --version: %v", err)
	}
	ver := parseLimaVersion(string(out))
	if !versionAtLeast(ver, limaMinVersion) {
		return nil, fmt.Sprintf("limactl %s is too old: dbcanvas needs %d.%d.%d or newer", strings.TrimSpace(string(out)), limaMinVersion[0], limaMinVersion[1], limaMinVersion[2])
	}
	if reason := limaHomeProblem(home); reason != "" {
		return nil, reason
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Sprintf("create %s: %v", home, err)
	}
	return &Lima{limactl: lc, ssh: sh, home: home, version: fmt.Sprintf("%d.%d.%d", ver[0], ver[1], ver[2])}, ""
}

// limaHomeFor is the Lima folder dbcanvas uses: DBCANVAS_LIMA_HOME, else <data folder>/lima, or,
// when that path is too long for Lima's sockets, ~/.dbcanvas-lima/<hash of the data folder>.
//
// The short folder is a real one, not a link to <data folder>/lima: Lima resolves a linked
// LIMA_HOME to its real path, and the sockets would be as long as before. It is named after the
// data folder, so two data folders never share one, and it holds data-folder.txt naming the data
// folder it serves, since deleting that folder does not delete these VMs.
func limaHomeFor(dataFolder string) string {
	if h := strings.TrimSpace(os.Getenv("DBCANVAS_LIMA_HOME")); h != "" {
		return h
	}
	home := filepath.Join(dataFolder, "lima")
	if limaHomeProblem(home) == "" {
		return home
	}
	short := limaShortHome(dataFolder)
	if short == "" || limaHomeProblem(short) != "" {
		return home // NewLima says why, and how to set DBCANVAS_LIMA_HOME
	}
	if os.MkdirAll(short, 0o700) == nil {
		os.WriteFile(filepath.Join(short, "data-folder.txt"), []byte(dataFolder+"\n"), 0o600)
	}
	return short
}

// limaShortHome is the short Lima folder for a data folder, or "" without a home folder.
func limaShortHome(dataFolder string) string {
	root := limaShortRoot()
	if root == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(dataFolder))
	return filepath.Join(root, hex.EncodeToString(sum[:8]))
}

// limaShortRoot holds the short Lima folders: ~/.dbcanvas-lima, or "" without a home folder.
var limaShortRoot = func() string {
	u, err := os.UserHomeDir()
	if err != nil || u == "" {
		return ""
	}
	return filepath.Join(u, ".dbcanvas-lima")
}

// limaLongestSocket is the longest name Lima makes room for in an instance folder: ssh keeps its
// control socket under ssh.sock with a random suffix of 16 characters while it is being made. Lima
// refuses to create an instance whose folder leaves less room ("instance name … too long").
const limaLongestSocket = "/ssh.sock.1234567890123456"

// limaSocketMax is the size of a Unix socket's path on goos, which Lima wants the path to be
// shorter than.
func limaSocketMax(goos string) int {
	if goos == "darwin" {
		return 104
	}
	return 108
}

// limaHomeProblem says why home is too long for Lima's sockets, or "".
func limaHomeProblem(home string) string { return limaHomeProblemOn(runtime.GOOS, limaRealPath(home)) }

func limaHomeProblemOn(goos, home string) string {
	if len(home)+1+len(limaInstanceName("x"))+len(limaLongestSocket) >= limaSocketMax(goos) {
		return fmt.Sprintf("the Lima folder %s is too long for Lima's sockets: set DBCANVAS_LIMA_HOME to a shorter path", home)
	}
	return ""
}

// limaRealPath is home as Lima counts it, with links resolved (/tmp is /private/tmp on macOS); the
// part of it that does not exist yet stays as it is.
func limaRealPath(home string) string {
	for dir, rest := filepath.Clean(home), ""; ; {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		up := filepath.Dir(dir)
		if up == dir {
			return home
		}
		dir, rest = up, filepath.Join(filepath.Base(dir), rest)
	}
}

// limaInstanceName is the Lima instance for a node's container name: short and stable.
func limaInstanceName(containerName string) string {
	sum := sha256.Sum256([]byte(containerName))
	return limaPrefix + hex.EncodeToString(sum[:])[:12]
}

// parseLimaVersion reads "limactl version 2.3.0" (or "2.3.0-beta.1") into numbers.
func parseLimaVersion(s string) [3]int {
	var v [3]int
	f := strings.Fields(s)
	if len(f) == 0 {
		return v
	}
	core, _, _ := strings.Cut(strings.TrimPrefix(f[len(f)-1], "v"), "-")
	for i, p := range strings.SplitN(core, ".", 3) {
		v[i], _ = strconv.Atoi(p)
	}
	return v
}

func versionAtLeast(v, min [3]int) bool {
	for i := range v {
		if v[i] != min[i] {
			return v[i] > min[i]
		}
	}
	return true
}

// --- images → Lima templates ------------------------------------------------

// limaTemplates maps "os/version" to the Lima template a VM is made from, over the OS list
// dbcanvas builds its node images for. DBCANVAS_LIMA_TEMPLATE_<OS>_<VER> (dots as underscores)
// overrides one, e.g. DBCANVAS_LIMA_TEMPLATE_UBUNTU_24_04=/path/to/own.yaml.
var limaTemplates = map[string]string{
	"oraclelinux/8":  "template:oraclelinux-8",
	"oraclelinux/9":  "template:oraclelinux-9",
	"oraclelinux/10": "template:oraclelinux-10",
	"ubuntu/22.04":   "template:ubuntu-22.04",
	"ubuntu/24.04":   "template:ubuntu-24.04",
	"debian/12":      "template:debian-12",
	"debian/13":      "template:debian-13",
}

func limaTemplate(os_, version string) (string, bool) {
	env := "DBCANVAS_LIMA_TEMPLATE_" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(os_+"_"+version))
	if t := strings.TrimSpace(os.Getenv(env)); t != "" {
		return t, true
	}
	t, ok := limaTemplates[os_+"/"+version]
	return t, ok
}

// systemdImageParts reads os, version and arch from a node image of the dbcanvas-systemd kind, or
// the Kubeadm node image built on it: "[registry/…/]dbcanvas-systemd:<os>-<version>-<arch>-<release>".
// ok is false for any other image, which a VM cannot stand in for.
func systemdImageParts(image string) (os_, version, arch string, ok bool) {
	repo, tag, found := strings.Cut(image[strings.LastIndex(image, "/")+1:], ":")
	if !found || (repo != "dbcanvas-systemd" && repo != "dbcanvas-kubeadm") {
		return "", "", "", false
	}
	p := strings.Split(tag, "-")
	if len(p) < 3 || p[0] == "" || p[1] == "" || (p[2] != "amd64" && p[2] != "arm64") {
		return "", "", "", false
	}
	return p[0], p[1], p[2], true
}

// limaArch is Lima's name for an architecture.
func limaArch(arch string) string {
	if arch == "amd64" {
		return "x86_64"
	}
	return "aarch64"
}

// limaVMType is the VM type for arch on this host: Lima's default for the host's own
// architecture (Apple's Virtualization framework on macOS, QEMU with KVM on Linux), QEMU under
// emulation for the other.
func limaVMType(arch string) string {
	if arch == runtime.GOARCH {
		return ""
	}
	return "qemu"
}

// qemuLookPath finds a QEMU system emulator; a variable so tests can stand in for the PATH.
var qemuLookPath = exec.LookPath

// limaQEMUBinary is the QEMU system emulator Lima runs a VM of arch with.
func limaQEMUBinary(arch string) string { return "qemu-system-" + limaArch(arch) }

// limaNeedsQEMU reports whether a VM of arch runs on QEMU on this host: every VM on Linux (with
// KVM for the host's own architecture), and on macOS the architecture that Apple's
// Virtualization framework does not run, under emulation.
func limaNeedsQEMU(goos, hostArch, arch string) bool {
	return goos == "linux" || arch != hostArch
}

// limaQEMUMissing says what is missing to run a VM of arch on this host, or "" when nothing is.
func limaQEMUMissing(arch string) string {
	if !limaNeedsQEMU(runtime.GOOS, runtime.GOARCH, arch) {
		return ""
	}
	bin := limaQEMUBinary(arch)
	if _, err := qemuLookPath(bin); err == nil {
		return ""
	}
	how := "install QEMU (macOS: brew install qemu)"
	if runtime.GOOS == "linux" {
		how = "install QEMU (Ubuntu or Debian: sudo apt install qemu-system-x86 qemu-utils, and qemu-system-arm qemu-efi-aarch64 for arm64 VMs)"
	}
	what := "an " + arch + " VM"
	if arch != runtime.GOARCH {
		what += " on this " + runtime.GOARCH + " machine"
	}
	return what + " runs on QEMU, and " + bin + " is not installed: " + how
}

// Default size of a VM whose node does not set one.
const (
	limaDefaultCPUs     = 2
	limaDefaultMemoryMB = 2048
)

// limaCreateArgs is the `limactl create` command line for a node. A VM that publishes no port is
// created in Lima's plain mode: no shared folders, no port forwarding, no containerd. One that
// publishes ports keeps all of that off but forwards exactly those ports, from bindIP on the host,
// and ignores every other port the guest listens on.
func limaCreateArgs(name, template, arch string, cpus, memoryMB int, forwards []PortMap, bindIP string) []string {
	if cpus <= 0 {
		cpus = limaDefaultCPUs
	}
	if memoryMB <= 0 {
		memoryMB = limaDefaultMemoryMB
	}
	args := []string{"create", "--tty=false", "--name=" + name,
		"--arch=" + limaArch(arch),
		"--cpus=" + strconv.Itoa(cpus),
		"--memory=" + strconv.FormatFloat(float64(memoryMB)/1024, 'f', -1, 64),
		// The user's own ~/.ssh keys stay out of the VM: dbcanvas reaches it with Lima's key.
		"--set", ".ssh.loadDotSSHPubKeys = false",
	}
	if len(forwards) == 0 {
		args = append(args, "--plain")
	} else {
		args = append(args, "--set", limaForwardsSet(forwards, bindIP))
	}
	if vt := limaVMType(arch); vt != "" {
		args = append(args, "--vm-type="+vt)
	}
	return append(args, template)
}

// limaForwardsSet is the yq expression for a VM that publishes ports: plain mode's settings
// spelled out (no shared folders, no containerd), the node's ports forwarded, every other port
// ignored.
func limaForwardsSet(forwards []PortMap, bindIP string) string {
	var rules []string
	for _, f := range forwards {
		if f.ContainerPort > 0 && f.HostPort > 0 {
			rules = append(rules, fmt.Sprintf(`{"guestPort": %d, "hostPort": %d, "hostIP": %q}`, f.ContainerPort, f.HostPort, bindIP))
		}
	}
	rules = append(rules, `{"guestPortRange": [1, 65535], "ignore": true}`)
	return ".mounts = [] | .containerd.system = false | .containerd.user = false | .portForwards = [" + strings.Join(rules, ", ") + "]"
}

// --- the baseline -----------------------------------------------------------

// The tooling the dbcanvas-systemd images bake in (images/rhel.Dockerfile,
// images/debian.Dockerfile), installed on a freshly booted VM: percona-release above all, which
// every database provisioner expects to find. TestLimaBaselineMatchesImages keeps the package
// lists in step with the Dockerfiles. systemd itself and the container unit trimming are left
// out: a VM boots systemd as it is.
const limaBaselineRHEL = `set -e
grep -q '^ip_resolve=' /etc/dnf/dnf.conf 2>/dev/null || echo 'ip_resolve=4' >> /etc/dnf/dnf.conf
yum -y install net-tools openldap-clients sysstat git iproute-tc which hostname sudo
rpm -q percona-release >/dev/null 2>&1 || yum -y install https://repo.percona.com/yum/percona-release-latest.noarch.rpm
percona-release setup pt
percona-release enable tools release
yum -y install percona-toolkit
yum clean all`

const limaBaselineDebian = `set -e
export DEBIAN_FRONTEND=noninteractive
# As in the node images (Debian's and Ubuntu's container images ship it): a package does not
# start its service when it is installed, so a node's provisioning starts it once configured.
printf '#!/bin/sh\nexit 101\n' > /usr/sbin/policy-rc.d
chmod 755 /usr/sbin/policy-rc.d
# A stalled mirror connection fails and is retried instead of hanging the deploy.
printf 'Acquire::http::Timeout "30";\nAcquire::https::Timeout "30";\nAcquire::Retries "3";\n' > /etc/apt/apt.conf.d/80dbcanvas-timeouts
apt-get update
apt-get install -y --no-install-recommends net-tools ldap-utils sysstat git iproute2 sudo wget gnupg2 lsb-release ca-certificates
if ! dpkg -s percona-release >/dev/null 2>&1; then
  wget -q -T 30 -t 3 -O /tmp/percona-release.deb "https://repo.percona.com/apt/percona-release_latest.$(lsb_release -sc)_all.deb"
  apt-get install -y /tmp/percona-release.deb
  rm -f /tmp/percona-release.deb
fi
percona-release setup pt
apt-get update
apt-get install -y --no-install-recommends percona-toolkit
apt-get clean`

// limaBaselineDebianKubeadm is limaBaselineDebian without the database tooling.
const limaBaselineDebianKubeadm = `set -e
export DEBIAN_FRONTEND=noninteractive
printf '#!/bin/sh\nexit 101\n' > /usr/sbin/policy-rc.d
chmod 755 /usr/sbin/policy-rc.d
printf 'Acquire::http::Timeout "30";\nAcquire::https::Timeout "30";\nAcquire::Retries "3";\n' > /etc/apt/apt.conf.d/80dbcanvas-timeouts
apt-get update
apt-get install -y --no-install-recommends net-tools sysstat git iproute2 sudo wget gnupg2 lsb-release ca-certificates
apt-get clean`

// limaBootOrder makes a VM's node services wait for its stack network at boot. A container's
// network exists before anything in it starts; a VM's link to the stack network comes up only
// once dbcanvas reaches it over ssh, after boot, so a database starting at boot would find no
// peers and no DNS and give up. dbcanvas-stack-link.service waits until the stack device has its
// address (or half an hour), and a systemd generator orders the node's own services after it, at
// every boot.
//
// The same drop-in bounds how long the node's own services take to stop, as a container's stop
// does: the link rides dbcanvas's ssh session, which shutdown ends early, so a service that
// reaches for its peers while stopping (repmgrd retrying its primary by name) would otherwise
// hold the VM's shutdown for as long as its unit allows — five minutes, or for ever.
//
// A node's own service is one whose unit file did not exist when this baseline ran: the ones its
// provisioning installs (mysql, postgresql-17, mongod, etcd, …). Every unit file present now is
// recorded, enabled or not, because a later package update can enable an operating-system unit
// (systemd-user-sessions, which gates logins, among them) — and holding one of those back would
// keep sshd's logins, and so the link itself, from ever coming up. The operating system's core
// units are left alone by name as well.
const limaBootOrder = `
# systemd-coredump keeps at most 1 GiB of a core by default: a database's core is bigger, and
# a truncated one has no symbols. A VM node keeps a whole core when its server dumps one
# (keepCoreDumps, the Query Runner's fatal core).
mkdir -p /etc/systemd/coredump.conf.d
printf '[Coredump]\nProcessSizeMax=32G\nExternalSizeMax=32G\n' > /etc/systemd/coredump.conf.d/50-dbcanvas.conf
mkdir -p /etc/dbcanvas /etc/systemd/system-generators
systemctl list-unit-files --no-legend --type=service | awk '{print $1}' | sort -u > /etc/dbcanvas/base-units
cat > /etc/systemd/system/dbcanvas-stack-link.service <<'UNIT'
[Unit]
Description=Wait for the stack network dbcanvas links this VM to
[Service]
Type=oneshot
RemainAfterExit=yes
TimeoutStartSec=infinity
ExecStart=/bin/sh -c 'for i in $(seq 1 1800); do ip -4 addr show dev ` + vmStackDev + ` 2>/dev/null | grep -q inet && exit 0; sleep 1; done'
UNIT
cat > /etc/systemd/system-generators/dbcanvas-stack-link <<'GEN'
#!/bin/sh
# Orders the node's own services — installed after dbcanvas prepared this VM — after its stack
# network. Units present then, and the operating system's core ones, are never held back.
for f in /etc/systemd/system/*.target.wants/*.service; do
  [ -e "$f" ] || continue
  u=$(basename "$f")
  t=$(echo "$u" | sed 's/@[^.]*\.service$/@.service/')
  case "$u" in
    systemd-*|sshd*|ssh.service|dbus*|getty@*|serial-getty@*|cloud-*|NetworkManager*|lima-*|firewalld*|auditd*|chrony*|rsyslog*|cron*|dbcanvas-*) continue ;;
  esac
  grep -qx -e "$u" -e "$t" /etc/dbcanvas/base-units 2>/dev/null && continue
  # The unit's own stop timeout stands: a database given minutes to flush keeps them. Only one
  # that waits forever (0 or infinity) is bounded, so it cannot hold a shutdown indefinitely.
  ts=$(cat "/etc/systemd/system/$u" "/usr/lib/systemd/system/$u" "/lib/systemd/system/$u" \
      "/etc/systemd/system/$t" "/usr/lib/systemd/system/$t" "/lib/systemd/system/$t" \
      /usr/lib/systemd/system/"$u".d/*.conf /lib/systemd/system/"$u".d/*.conf /etc/systemd/system/"$u".d/*.conf 2>/dev/null |
    sed -n 's/^[[:space:]]*Timeout\(Stop\)\{0,1\}Sec=[[:space:]]*//p' | tail -n 1)
  stop=''
  case "$ts" in 0|0s|infinity) stop='[Service]\nTimeoutStopSec=300\n' ;; esac
  mkdir -p "$1/$u.d"
  printf "[Unit]\nWants=dbcanvas-stack-link.service\nAfter=dbcanvas-stack-link.service\n$stop" > "$1/$u.d/dbcanvas-stack-link.conf"
done
GEN
chmod 755 /etc/systemd/system-generators/dbcanvas-stack-link
systemctl daemon-reload`

// limaDatabaseCores is for a VM whose node is a database server (coreTakeEngine). Ubuntu pipes
// cores to apport, which reports crashes of Ubuntu's own packages and keeps no core of a database's;
// it sets core_pattern when it starts, at every boot, so it is turned off here. Any other VM keeps
// its distribution's setting: on a Kubernetes node core_pattern decides about every pod's cores.
const limaDatabaseCores = `
if [ -e /usr/share/apport/apport ]; then
  systemctl disable --now apport.service >/dev/null 2>&1 || true
  systemctl mask apport.service >/dev/null 2>&1 || true
  mkdir -p ` + coreArmCrashDir + `
  chmod 1777 ` + coreArmCrashDir + `
  echo 'kernel.core_pattern=` + coreArmCrashDir + `/core.%e.%p.%t' > /etc/sysctl.d/60-dbcanvas-core.conf
  sysctl -q -p /etc/sysctl.d/60-dbcanvas-core.conf
fi`

// limaPrepareScript is what a new VM runs to become a node: its hostname, the image's tooling,
// its SELinux mode, a Kubeadm node's container runtime, and, last, the boot ordering. That comes
// last because it records the units present when it runs: what the preparation installed
// (containerd on a Kubeadm node among it) is the VM's own and starts at boot without waiting for
// the stack network; only what the node's provisioning installs after it waits.
func limaPrepareScript(m limaMeta, kubeadm bool) string {
	base := limaBaselineScript(m.OS)
	if kubeadm && isDebianOS(m.OS) {
		// The Kubeadm node image is plain Ubuntu, without the database tooling (Percona Toolkit)
		// the other node images carry: a Kubernetes node needs neither it nor its repository.
		base = limaBaselineDebianKubeadm
	}
	script := base + limaSELinuxScript(m.SELinux) + limaNetemModule
	if kubeadm {
		script += limaKubeadmBaseline
	}
	if m.DatabaseCores {
		script += limaDatabaseCores
	}
	script += limaBootOrder
	if m.Hostname != "" {
		script = "hostnamectl set-hostname " + shellQuote(m.Hostname) + "\n" + script
	}
	return script
}

// limaNetemModule loads the netem queueing discipline at every boot, for the node's network
// conditions (netem.go). Oracle Linux's UEK kernel ships it but denies loading it on demand, so
// tc cannot add it by itself; a module asked for by name loads all the same.
const limaNetemModule = `
echo sch_netem > /etc/modules-load.d/dbcanvas-netem.conf
modprobe sch_netem 2>/dev/null || true`

// isKubeadmImage reports whether image is the Kubeadm node image.
func isKubeadmImage(image string) bool {
	repo, _, _ := strings.Cut(image[strings.LastIndex(image, "/")+1:], ":")
	return repo == "dbcanvas-kubeadm"
}

// limaKubeadmBaseline brings a VM to what the Kubeadm node image (images/kubeadm.Dockerfile)
// holds: containerd with the systemd cgroup driver the kubelet expects, crictl pointed at it, the
// kubelet ordered after containerd, kubeadm's preflight tools, and the kernel modules and sysctls a
// node's pod network needs. The Kubernetes packages themselves are installed at deploy, for the
// cluster's release, as on a container node. The image's container-only boot fixes (cgroup
// delegation, a stand-in kernel config) have no place on a VM, whose kernel is its own.
const limaKubeadmBaseline = `
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends ca-certificates curl gpg apt-transport-https \
  containerd conntrack socat ebtables iptables ipset kmod iproute2 iputils-ping net-tools dnsutils \
  openssh-server openssh-client bash-completion vim less jq sudo
mkdir -p /etc/containerd /etc/systemd/system/kubelet.service.d
containerd config default > /etc/containerd/config.toml
sed -i 's/SystemdCgroup = false/SystemdCgroup = true/' /etc/containerd/config.toml
printf 'runtime-endpoint: unix:///run/containerd/containerd.sock\nimage-endpoint: unix:///run/containerd/containerd.sock\n' > /etc/crictl.yaml
printf '[Unit]\nWants=containerd.service\nAfter=containerd.service\n' > /etc/systemd/system/kubelet.service.d/05-containerd.conf
printf 'overlay\nbr_netfilter\n' > /etc/modules-load.d/kubernetes.conf
modprobe overlay
modprobe br_netfilter
printf 'net.ipv4.ip_forward = 1\nnet.bridge.bridge-nf-call-iptables = 1\nnet.bridge.bridge-nf-call-ip6tables = 1\n' > /etc/sysctl.d/90-kubernetes.conf
sysctl --system >/dev/null
swapoff -a
sed -i '/[[:space:]]swap[[:space:]]/d' /etc/fstab
systemctl daemon-reload
systemctl enable containerd >/dev/null 2>&1
systemctl restart containerd`

// limaSELinuxScript sets the VM's SELinux mode, now and for every boot, where the OS has
// SELinux; "" keeps the OS's own (enforcing on Oracle Linux).
func limaSELinuxScript(mode string) string {
	if mode != selinuxEnforcing && mode != selinuxPermissive {
		return ""
	}
	set := "1"
	if mode == selinuxPermissive {
		set = "0"
	}
	return `
if [ -f /etc/selinux/config ]; then
  sed -i 's/^SELINUX=.*/SELINUX=` + mode + `/' /etc/selinux/config
  command -v setenforce >/dev/null && setenforce ` + set + ` || true
fi`
}

// limaBaselineScript is the image's tooling for an OS family. limaBootOrder is not part of it: it
// records the units present when it runs, so it comes last, after everything the VM's preparation
// installs (see baseline).
func limaBaselineScript(os_ string) string {
	if isDebianOS(os_) {
		return limaBaselineDebian
	}
	return limaBaselineRHEL
}

// --- running limactl --------------------------------------------------------

// run runs limactl with LIMA_HOME set, returning stdout and stderr.
func (l *Lima) run(ctx context.Context, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, l.limactl, args...)
	cmd.Env = append(os.Environ(), "LIMA_HOME="+l.home)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

func (l *Lima) dir(id string) string { return filepath.Join(l.home, id) }

func (l *Lima) metaPath(id string) string { return filepath.Join(l.dir(id), "dbcanvas.json") }

func (l *Lima) loadMeta(id string) (limaMeta, bool) {
	b, err := os.ReadFile(l.metaPath(id))
	if err != nil {
		return limaMeta{}, false
	}
	var m limaMeta
	return m, json.Unmarshal(b, &m) == nil && m.Name != ""
}

func (l *Lima) saveMeta(id string, m limaMeta) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(l.metaPath(id), b, 0o600)
}

// limaInstance is one row of `limactl list --json`.
type limaInstance struct {
	Name   string `json:"name"`
	Status string `json:"status"` // Running, Stopped, Broken, …
	Memory int64  `json:"memory"` // bytes the VM is given
}

// instances lists the instances in the Lima folder by name.
func (l *Lima) instances(ctx context.Context) (map[string]limaInstance, error) {
	out, errb, err := l.run(ctx, "list", "--json")
	if err != nil {
		return nil, fmt.Errorf("limactl list: %v: %s", err, limaTail(errb, 300))
	}
	return parseLimaList(out), nil
}

// parseLimaList reads `limactl list --json`: one JSON object per line.
func parseLimaList(out string) map[string]limaInstance {
	res := map[string]limaInstance{}
	for _, line := range strings.Split(out, "\n") {
		var in limaInstance
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &in) == nil && in.Name != "" {
			res[in.Name] = in
		}
	}
	return res
}

// state is an instance's state in Docker's words: running, exited, or "" when it is gone.
func (l *Lima) state(ctx context.Context, id string) string {
	all, err := l.instances(ctx)
	if err != nil {
		return ""
	}
	in, ok := all[id]
	if !ok {
		return ""
	}
	return limaStateToDocker(in.Status)
}

func limaStateToDocker(st string) string {
	switch st {
	case "Running":
		return "running"
	case "Stopped":
		return "exited"
	default:
		return strings.ToLower(st)
	}
}

// --- Engine: host facts and images ------------------------------------------

func (l *Lima) Ping(ctx context.Context) error {
	_, errb, err := l.run(ctx, "list", "--json")
	if err != nil {
		return fmt.Errorf("limactl: %v: %s", err, limaTail(errb, 200))
	}
	return nil
}

// HostArch is the machine's own architecture in Docker's words (x86_64, aarch64).
func (l *Lima) HostArch(ctx context.Context) string { return limaArch(runtime.GOARCH) }

// HostResources is unknown (zeroes): callers then skip their capacity checks.
func (l *Lima) HostResources(ctx context.Context) (int, int64) { return 0, 0 }

// Lima downloads a template's image itself when an instance is created, and caches it.
func (l *Lima) ImageExists(ctx context.Context, ref string) (bool, error)         { return true, nil }
func (l *Lima) EnsureImage(ctx context.Context, repo, tag, platform string) error { return nil }
func (l *Lima) ImageRemove(ctx context.Context, ref string)                       {}

// --- Engine: networks and volumes -------------------------------------------
//
// A VM joins its stack's Docker network through the Intranet, so there is no Lima-side network
// to create, and a VM keeps its data on its own disk.

func (l *Lima) NetworkEnsure(ctx context.Context, name string) error { return nil }
func (l *Lima) NetworkRemove(ctx context.Context, name string)       {}
func (l *Lima) NetworkSubnet(ctx context.Context, name string) (string, error) {
	return "", fmt.Errorf("network %s: subnets belong to Docker", name)
}
func (l *Lima) VolumeCreate(ctx context.Context, name string) error { return nil }
func (l *Lima) VolumeRemove(ctx context.Context, name string)       {}

// --- Engine: lifecycle -------------------------------------------------------

// limaBootTimeout bounds `limactl start`: an emulated VM takes minutes to boot.
func limaBootTimeout(arch string) time.Duration {
	if arch != runtime.GOARCH {
		return 30 * time.Minute
	}
	return 10 * time.Minute
}

// ContainerCreate makes and boots a VM for the node and brings it to the image's baseline. The
// returned id is the Lima instance name.
func (l *Lima) ContainerCreate(ctx context.Context, spec ContainerSpec) (string, error) {
	os_, version, arch, ok := systemdImageParts(spec.Image)
	if !ok {
		return "", fmt.Errorf("a VM cannot stand in for image %q: only nodes built on the dbcanvas-systemd OS images can run as a VM", spec.Image)
	}
	if p, err := normalizePlatform(spec.Platform); err == nil {
		arch = p
	}
	template, ok := limaTemplate(os_, version)
	if !ok {
		return "", fmt.Errorf("no Lima template for %s %s", os_, version)
	}
	id := limaInstanceName(spec.Name)
	if _, ok := l.loadMeta(id); ok {
		return "", fmt.Errorf("a VM for %s exists already (%s)", spec.Name, id)
	}

	if l.portGuard != nil {
		if err := l.portGuard(ctx, &spec); err != nil {
			return "", err
		}
	}
	bind := bindIP()
	ports := map[int]int{}
	for _, m := range spec.PublishMap {
		if m.ContainerPort > 0 && m.HostPort > 0 {
			ports[m.ContainerPort] = m.HostPort
		}
	}
	l.createMu.Lock()
	_, errb, err := l.run(ctx, limaCreateArgs(id, template, arch, spec.CPUs, spec.MemoryMB, spec.PublishMap, bind)...)
	l.createMu.Unlock()
	if err != nil {
		l.ContainerRemove(ctx, id)
		return "", fmt.Errorf("limactl create %s (%s): %v: %s", spec.Name, template, err, limaTail(errb, 800))
	}
	meta := limaMeta{Name: spec.Name, Hostname: spec.Hostname, OS: os_, Version: version, Arch: arch, Network: spec.Network, IP: spec.IPv4Address, SELinux: spec.SELinux, DatabaseCores: spec.DatabaseCores}
	if len(ports) > 0 {
		meta.Ports, meta.BindIP = ports, bind
	}
	if err := l.saveMeta(id, meta); err != nil {
		l.ContainerRemove(ctx, id)
		return "", err
	}
	if err := l.start(ctx, id, arch); err != nil {
		l.ContainerRemove(ctx, id)
		return "", err
	}
	if err := l.baseline(ctx, id, meta, isKubeadmImage(spec.Image)); err != nil {
		l.ContainerRemove(ctx, id)
		return "", err
	}
	return id, nil
}

func (l *Lima) start(ctx context.Context, id, arch string) error {
	timeout := limaBootTimeout(arch)
	_, errb, err := l.run(ctx, "start", "--tty=false", "--timeout="+timeout.String(), id)
	if err != nil {
		return fmt.Errorf("limactl start %s: %v: %s", id, err, limaTail(errb, 800))
	}
	l.dropSSH(id)
	return nil
}

// baseline sets the hostname and installs the image's tooling, retrying the way a flaky mirror
// needs. Idempotent, so a redeploy runs it again harmlessly.
// limaBaselineAttempt bounds one attempt at preparing a VM. A healthy one takes 2 to 5 minutes.
const limaBaselineAttempt = 12 * time.Minute

func (l *Lima) baseline(ctx context.Context, id string, m limaMeta, kubeadm bool) error {
	script := limaPrepareScript(m, kubeadm)
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		// Each attempt is bounded: a VM whose network stalls fails the deploy with apt's last
		// lines rather than showing "Creating container" for ever.
		actx, cancel := context.WithTimeout(ctx, limaBaselineAttempt+time.Minute)
		res, err := l.Exec(actx, id, []string{"timeout", "-k", "10", strconv.Itoa(int(limaBaselineAttempt.Seconds())), "bash", "-c", script}, nil)
		cancel()
		if err == nil && res.Code == 0 {
			return nil
		}
		if err != nil {
			last = err
		} else if res.Code == 124 {
			last = fmt.Errorf("no progress within %s: %s", limaBaselineAttempt, limaTail(strings.TrimSpace(res.Stderr+"\n"+res.Stdout), 400))
		} else {
			last = fmt.Errorf("exit %d: %s", res.Code, limaTail(strings.TrimSpace(res.Stderr+"\n"+res.Stdout), 400))
		}
		log.Printf("lima: prepare %s, attempt %d: %v", m.Name, attempt, last)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("prepare VM %s: %v", m.Name, last)
}

func (l *Lima) ContainerStart(ctx context.Context, id string) error {
	if l.state(ctx, id) == "running" {
		return nil
	}
	m, _ := l.loadMeta(id)
	return l.start(ctx, id, m.Arch)
}

func (l *Lima) ContainerStop(ctx context.Context, id string) error {
	if l.state(ctx, id) != "running" {
		return nil
	}
	_, errb, err := l.run(ctx, "stop", id)
	l.dropSSH(id)
	if err != nil {
		return fmt.Errorf("limactl stop %s: %v: %s", id, err, limaTail(errb, 400))
	}
	return nil
}

func (l *Lima) ContainerKill(ctx context.Context, id string) error {
	_, errb, err := l.run(ctx, "stop", "--force", id)
	l.dropSSH(id)
	if err != nil {
		return fmt.Errorf("limactl stop --force %s: %v: %s", id, err, limaTail(errb, 400))
	}
	return nil
}

func (l *Lima) ContainerRestart(ctx context.Context, id string) error {
	if err := l.ContainerStop(ctx, id); err != nil {
		return err
	}
	return l.ContainerStart(ctx, id)
}

// ContainerRemove deletes the VM, its disk and its folder. Best-effort, and detached from the
// caller's context: teardown often runs right after a deploy was cancelled.
func (l *Lima) ContainerRemove(ctx context.Context, id string) {
	if !strings.HasPrefix(id, limaPrefix) {
		return // never touch an instance this engine did not create
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if _, errb, err := l.run(ctx, "delete", "--force", id); err != nil && !strings.Contains(errb, "not found") && !strings.Contains(errb, "No instance") {
		log.Printf("lima: delete %s: %v: %s", id, err, limaTail(errb, 300))
	}
	l.dropSSH(id)
	os.RemoveAll(l.dir(id))
}

// ContainerUpdate is not applied to a VM: its CPUs and memory are fixed while it runs.
func (l *Lima) ContainerUpdate(ctx context.Context, id string, nanoCPUs, memBytes int64) error {
	return nil
}

// --- Engine: lookup ----------------------------------------------------------

// managed is every instance this engine made, by id, with its metadata.
func (l *Lima) managed() map[string]limaMeta {
	out := map[string]limaMeta{}
	entries, _ := os.ReadDir(l.home)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), limaPrefix) {
			continue
		}
		if m, ok := l.loadMeta(e.Name()); ok {
			out[e.Name()] = m
		}
	}
	return out
}

func (l *Lima) ContainerByName(ctx context.Context, name string) (string, bool, error) {
	id := limaInstanceName(name)
	if m, ok := l.loadMeta(id); ok && m.Name == name {
		return id, true, nil
	}
	return "", false, nil
}

func (l *Lima) ContainersByNamePrefix(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	for id, m := range l.managed() {
		if strings.HasPrefix(m.Name, prefix) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ContainerIP is the VM's address on the stack network.
func (l *Lima) ContainerIP(ctx context.Context, id, network string) (string, error) {
	if m, ok := l.loadMeta(id); ok && m.IP != "" && (network == "" || m.Network == network) {
		return m.IP, nil
	}
	return "", fmt.Errorf("VM %s has no address on %s", id, network)
}

// ContainerPort is the host port a VM's guest port is forwarded from ("<port>/tcp"), as Docker's
// ContainerPort returns a container's.
func (l *Lima) ContainerPort(ctx context.Context, id, portProto string) (string, error) {
	guest, _, _ := strings.Cut(portProto, "/")
	g, _ := strconv.Atoi(guest)
	if m, ok := l.loadMeta(id); ok {
		if hp := m.Ports[g]; hp > 0 {
			return strconv.Itoa(hp), nil
		}
	}
	return "", fmt.Errorf("port %s is not published for VM %s", portProto, id)
}

// ContainerPorts is every forwarded port of one VM, guest port → host port.
func (l *Lima) ContainerPorts(ctx context.Context, id string) (map[int]int, error) {
	out := map[int]int{}
	if m, ok := l.loadMeta(id); ok {
		for g, h := range m.Ports {
			out[g] = h
		}
	}
	return out, nil
}

// ListPublishedPorts is every host port a VM is forwarded from, host port → container name.
func (l *Lima) ListPublishedPorts(ctx context.Context) (map[int]string, error) {
	out := map[int]string{}
	for _, m := range l.managed() {
		for _, h := range m.Ports {
			out[h] = m.Name
		}
	}
	return out, nil
}

// pinnedPorts is each VM's forwarded host ports by container name, for rebuilding the host port
// book at start (reseedHostPorts).
func (l *Lima) pinnedPorts() map[string][]int {
	out := map[string][]int{}
	for _, m := range l.managed() {
		for _, h := range m.Ports {
			out[m.Name] = append(out[m.Name], h)
		}
	}
	return out
}

// ListManaged lists every VM this engine made, with its state, by container name.
func (l *Lima) ListManaged(ctx context.Context) ([]ContainerInfo, error) {
	all, err := l.instances(ctx)
	if err != nil {
		return nil, err
	}
	var out []ContainerInfo
	for id, m := range l.managed() {
		st := "missing"
		if in, ok := all[id]; ok {
			st = limaStateToDocker(in.Status)
		}
		out = append(out, ContainerInfo{ID: id, Name: m.Name, State: st})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// limaTail is the last n bytes of s.
func limaTail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// Compile-time proof Lima implements Engine.
var _ Engine = (*Lima)(nil)
