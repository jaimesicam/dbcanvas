package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Docker is a tiny Docker Engine API client speaking HTTP over the unix socket
// using only the standard library — no SDK, no docker CLI, so dbcanvas stays a
// single static binary. Container paths are unversioned (the daemon uses its
// default API version).
type Docker struct {
	http *http.Client
	// sock is the endpoint, read with Endpoint. It changes when Docker started elsewhere than
	// where it was looked for at start (refreshDockerEndpoint, dockerstate.go).
	sock          atomic.Pointer[string]
	throttleCache // resolved host block device for --device-read-bps/--device-write-bps
	// portGuard chooses, checks and reserves every host port a create publishes
	// (hostports.go). Nil in tests that build a bare client.
	portGuard func(ctx context.Context, spec *ContainerSpec) error
	// pullMissing fetches an image a container create found missing (imagepull.go); the
	// create is then tried once more. Nil leaves a missing image an error.
	pullMissing func(ctx context.Context, ref string) error
	selfOnce    sync.Once
	selfImg     string // the app's own image when it runs in a container, else ""
}

// dialDocker connects to the Docker API at sock: a named pipe when it names one, else a Unix
// socket. Nothing there is errDockerDown, which says how to start Docker (dockerstate.go).
func dialDocker(ctx context.Context, sock string) (net.Conn, error) {
	var c net.Conn
	var err error
	if p, ok := dockerPipePath(sock); ok {
		c, err = dialPipe(ctx, p)
	} else {
		c, err = (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}
	return c, dockerDownErr(sock, err)
}

// dockerPipePath is the Windows path (\\.\pipe\docker_engine) of a named-pipe endpoint
// written in any of the forms Docker uses: npipe:////./pipe/docker_engine, //./pipe/docker_engine
// or \\.\pipe\docker_engine. ok is false for anything else, a Unix socket's path.
func dockerPipePath(sock string) (string, bool) {
	s := strings.TrimPrefix(sock, "npipe://")
	s = strings.ReplaceAll(s, "/", `\`)
	if strings.HasPrefix(strings.ToLower(s), `\\.\pipe\`) && len(s) > len(`\\.\pipe\`) {
		return s, true
	}
	return "", false
}

// dockerHostURL is sock as a DOCKER_HOST value, for the tools dbcanvas runs (k3d).
func dockerHostURL(sock string) string {
	if p, ok := dockerPipePath(sock); ok {
		return "npipe://" + strings.ReplaceAll(p, `\`, "/")
	}
	return "unix://" + sock
}

// NewDocker returns a client bound to the given Docker endpoint: a Unix socket's path, or on
// Windows a named pipe (see dockerPipePath).
func NewDocker(sock string) *Docker {
	d := &Docker{}
	d.sock.Store(&sock)
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialDocker(ctx, d.Endpoint())
		},
	}
	d.http = &http.Client{Transport: tr}
	return d
}

// Endpoint is where the client reaches Docker: a Unix socket's path or a named pipe.
func (d *Docker) Endpoint() string {
	if p := d.sock.Load(); p != nil {
		return *p
	}
	return ""
}

// setEndpoint points the client at sock, dropping connections kept to the old one.
func (d *Docker) setEndpoint(sock string) {
	d.sock.Store(&sock)
	if tr, ok := d.http.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
}

func (d *Docker) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return d.http.Do(req)
}

// drain reads and closes a response body, returning its bytes.
func drain(resp *http.Response) []byte {
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return b
}

// errBody builds an error from a non-2xx Docker response.
func errBody(action string, resp *http.Response) error {
	b := drain(resp)
	msg := strings.TrimSpace(string(b))
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &e) == nil && e.Message != "" {
		msg = e.Message
	}
	return fmt.Errorf("docker %s: %s (%d)", action, msg, resp.StatusCode)
}

// Ping reports whether the Docker daemon is reachable.
func (d *Docker) Ping(ctx context.Context) error {
	resp, err := d.do(ctx, "GET", "/_ping", nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return errBody("ping", resp) // reads the body for Docker's message, so it is not drained first
	}
	drain(resp)
	return nil
}

// HostArch returns the Docker daemon's host architecture (e.g. "x86_64",
// "aarch64") from /info, or "" if it can't be determined. Used to detect
// cross-arch emulation (an amd64 container on an arm64 host runs under QEMU or,
// on Apple Silicon + Rancher/colima, Rosetta).
func (d *Docker) HostArch(ctx context.Context) string {
	resp, err := d.do(ctx, "GET", "/info", nil)
	if err != nil {
		return ""
	}
	defer drain(resp)
	if resp.StatusCode != 200 {
		return ""
	}
	var info struct {
		Architecture string `json:"Architecture"`
	}
	if json.NewDecoder(resp.Body).Decode(&info) != nil {
		return ""
	}
	return info.Architecture
}

// HostResources returns the Docker host's CPU count and total memory from /info. Used to sanity
// -check a K3D cluster's requested CPU/memory budget against the machine it will actually run on
// (k3d.go). Zeroes mean "unknown" — the caller then skips the check rather than guessing.
func (d *Docker) HostResources(ctx context.Context) (ncpu int, memBytes int64) {
	resp, err := d.do(ctx, "GET", "/info", nil)
	if err != nil {
		return 0, 0
	}
	defer drain(resp)
	if resp.StatusCode != 200 {
		return 0, 0
	}
	var info struct {
		NCPU     int   `json:"NCPU"`
		MemTotal int64 `json:"MemTotal"`
	}
	if json.NewDecoder(resp.Body).Decode(&info) != nil {
		return 0, 0
	}
	return info.NCPU, info.MemTotal
}

// CgroupVersion is the Docker host's cgroup version ("1" or "2") from /info, or ""
// when it cannot be determined. Disk limits on a running container need "2".
func (d *Docker) CgroupVersion(ctx context.Context) string {
	resp, err := d.do(ctx, "GET", "/info", nil)
	if err != nil {
		return ""
	}
	defer drain(resp)
	if resp.StatusCode != 200 {
		return ""
	}
	var info struct {
		CgroupVersion string `json:"CgroupVersion"`
	}
	if json.NewDecoder(resp.Body).Decode(&info) != nil {
		return ""
	}
	return info.CgroupVersion
}

// ContainerUpdate applies CPU/memory limits to an existing container. k3d has no CPU flag (only
// --servers-memory/--agents-memory), so a K3D cluster's CPU budget is imposed here, after k3d has
// created the k3s node containers. Zero values leave that limit untouched.
func (d *Docker) ContainerUpdate(ctx context.Context, id string, nanoCPUs, memBytes int64) error {
	body := map[string]any{}
	if nanoCPUs > 0 {
		body["NanoCpus"] = nanoCPUs
	}
	if memBytes > 0 {
		body["Memory"] = memBytes
		body["MemorySwap"] = memBytes // no swap headroom: the limit means what it says
	}
	if len(body) == 0 {
		return nil
	}
	resp, err := d.do(ctx, "POST", "/containers/"+id+"/update", body)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode != 200 {
		return errBody("update container", resp)
	}
	return nil
}

// ImageExists reports whether an image reference is present locally. The ref
// (repo:tag) is used verbatim — Docker matches the literal name, and escaping
// the ':' would break the lookup.
func (d *Docker) ImageExists(ctx context.Context, ref string) (bool, error) {
	resp, err := d.do(ctx, "GET", "/images/"+ref+"/json", nil)
	if err != nil {
		return false, err
	}
	drain(resp)
	switch resp.StatusCode {
	case 200:
		return true, nil
	case 404:
		return false, nil
	default:
		return false, errBody("inspect image", resp)
	}
}

// platformAMD64 pins images that are published for linux/amd64 only (the PMM
// server, MClusterAdmin). Without it the daemon resolves the manifest list
// against the *host* platform, so on Apple Silicon it looks for a linux/arm64
// entry that does not exist and mis-resolves against the buildkit
// "unknown/unknown" attestation manifest. Under Rosetta/qemu the amd64 image
// runs fine; on bare arm64 this at least fails with an honest "no amd64 match".
const platformAMD64 = "linux/amd64"

// pullPlatform is the platform used for the multi-arch images DBCanvas pulls
// (Keycloak, SeaweedFS, Valkey). It follows DOCKER_PLATFORM — the single
// platform this installation targets — rather than whatever the host happens
// to be. See images/platform.sh.
func pullPlatform() string { return envOr("DOCKER_PLATFORM", platformAMD64) }

// k8sPlatform is the platform every Kubernetes node targets: the k3s nodes of a K3D frame,
// the nodes of a Kubeadm frame, and the Ceph node that serves them. Deliberately independent
// of pullPlatform/DOCKER_PLATFORM: a Kubernetes node runs its *own* containerd/runc, and
// under emulation that inner runtime cannot create a pod sandbox at all — containerd reports
// "seccomp is not supported", because the translator refuses the seccomp prctl, and every
// static pod and every pod that asks for RuntimeDefault fails. A Kubernetes node has to run
// on the host's native architecture regardless of what platform the rest of the
// installation targets.
//
// K8S_PLATFORM sets it. Must match resolve_k8s_platform in images/platform.sh, which builds
// the kubeadm node image.
func k8sPlatform() string {
	if v := strings.TrimSpace(os.Getenv("K8S_PLATFORM")); v != "" {
		return v
	}
	return platformAMD64
}

// k8sArch is k8sPlatform's architecture — "amd64" or "arm64" — as image tags spell it.
func k8sArch() string {
	if k8sPlatform() == "linux/arm64" {
		return "arm64"
	}
	return "amd64"
}

// ImagePull pulls an image reference (repo:tag) from its registry, blocking
// until the pull stream completes. The streamed JSON progress is drained and
// discarded; a non-2xx response or a transport error is returned.
//
// platform ("linux/amd64", "linux/arm64") selects the manifest-list entry. When
// empty the daemon picks the host's platform, which is almost never what we want
// for a single-platform image — always pass one.
func (d *Docker) ImagePull(ctx context.Context, repo, tag, platform string) error {
	q := url.Values{"fromImage": {repo}, "tag": {tag}}
	if platform != "" {
		q.Set("platform", platform)
	}
	resp, err := d.do(ctx, "POST", "/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errBody("pull image", resp)
	}
	// The body streams newline-delimited JSON until the pull finishes; reading
	// it to EOF is what makes this call block until the image is present. A pull
	// that fails after it started (an unknown manifest, a denied layer) still
	// answers 200 and says so in the stream, so the stream is read for it.
	dec := json.NewDecoder(resp.Body)
	for {
		var m struct {
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&m); err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("pull image: %v", err)
		}
		if msg := firstNonEmpty(m.ErrorDetail.Message, m.Error); msg != "" {
			io.Copy(io.Discard, resp.Body)
			return fmt.Errorf("%s", msg)
		}
	}
}

// ImageID is a local image's ID ("" when it is not there).
func (d *Docker) ImageID(ctx context.Context, ref string) (string, error) {
	resp, err := d.do(ctx, "GET", "/images/"+ref+"/json", nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode == 404 {
		drain(resp)
		return "", nil
	}
	if resp.StatusCode != 200 {
		return "", errBody("inspect image", resp)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// ContainerImageID is the ID of the image a container was created from.
func (d *Docker) ContainerImageID(ctx context.Context, id string) (string, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+id+"/json", nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", errBody("inspect container", resp)
	}
	var out struct {
		Image string `json:"Image"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	return out.Image, nil
}

// ImageArch is a local image's architecture (amd64, arm64).
func (d *Docker) ImageArch(ctx context.Context, ref string) (string, error) {
	resp, err := d.do(ctx, "GET", "/images/"+ref+"/json", nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", errBody("inspect image", resp)
	}
	var out struct {
		Architecture string `json:"Architecture"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	return out.Architecture, nil
}

// ImageTag gives the local image src the name repo:tag as well.
func (d *Docker) ImageTag(ctx context.Context, src, repo, tag string) error {
	q := url.Values{"repo": {repo}, "tag": {tag}}
	resp, err := d.do(ctx, "POST", "/images/"+src+"/tag?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != 201 {
		return errBody("tag image", resp)
	}
	drain(resp)
	return nil
}

// RemoteImageExists asks the registry, through the daemon and without pulling, whether it
// has ref (registry/repo:tag) — for platform, when the registry lists platforms for it.
func (d *Docker) RemoteImageExists(ctx context.Context, ref, platform string) error {
	resp, err := d.do(ctx, "GET", "/distribution/"+ref+"/json", nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return errBody("look up image", resp)
	}
	var out struct {
		Platforms []struct {
			Architecture string `json:"architecture"`
			OS           string `json:"os"`
		} `json:"Platforms"`
	}
	if json.Unmarshal(drain(resp), &out) != nil || len(out.Platforms) == 0 || platform == "" {
		return nil
	}
	var have []string
	for _, p := range out.Platforms {
		if p.OS+"/"+p.Architecture == platform {
			return nil
		}
		have = append(have, p.OS+"/"+p.Architecture)
	}
	return fmt.Errorf("it has %s, not %s", strings.Join(have, ", "), platform)
}

// PutArchive extracts a tar archive into dir inside a container (the Docker
// "upload to container" endpoint). Used to place several files at once.
func (d *Docker) PutArchive(ctx context.Context, id, dir string, tarball []byte) error {
	return d.PutArchiveStream(ctx, id, dir, bytes.NewReader(tarball))
}

// PutArchiveStream is PutArchive reading the tar from r, so a multi-gigabyte
// upload never has to exist in memory: the reader is the request body and Go's
// http client pumps it straight to the daemon (chunked, since the length is
// unknown).
func (d *Docker) PutArchiveStream(ctx context.Context, id, dir string, r io.Reader) error {
	req, err := http.NewRequestWithContext(ctx, "PUT",
		"http://docker/containers/"+id+"/archive?path="+url.QueryEscape(dir), r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := d.http.Do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return errBody("put archive", resp) // reads the body for Docker's message, so it is not drained first
	}
	drain(resp)
	return nil
}

// GetArchiveStream reads path out of a container as a tar stream (the Docker
// "download from container" endpoint). The caller closes the reader; the body is
// deliberately NOT drained here, since streaming it is the whole point.
func (d *Docker) GetArchiveStream(ctx context.Context, id, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET",
		"http://docker/containers/"+id+"/archive?path="+url.QueryEscape(path), nil)
	if err != nil {
		return nil, err
	}
	resp, err := d.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, errBody("get archive "+path, resp)
	}
	return resp.Body, nil
}

// NetworkEnsure creates a user-defined bridge network if it does not exist.
func (d *Docker) NetworkEnsure(ctx context.Context, name string) error {
	resp, err := d.do(ctx, "GET", "/networks/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	drain(resp)
	if resp.StatusCode == 200 {
		return nil
	}
	// A /24 of its own, found free (subnets.go), rather than one of Docker's scarce default pools.
	space, err := subnetSearchSpace()
	if err != nil {
		return err
	}
	avoid, err := d.stackSubnetAvoid(ctx)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 10; attempt++ {
		subnet, ok := pickSubnet(space, avoid, instanceName)
		if !ok {
			return fmt.Errorf("%w: every /%d in %s overlaps a Docker network, one of Docker's default pools, "+
				"this host's networks or a Kubernetes range — remove unused Docker networks, or name more room "+
				"in networkRange (~/.dbcanvas/config.yaml)", errNoSubnet, stackPrefix, cidrList(space))
		}
		resp, err = d.do(ctx, "POST", "/networks/create", map[string]any{
			"Name": name, "Driver": "bridge",
			"IPAM": map[string]any{"Config": []map[string]any{{
				"Subnet": subnet.String(), "IPRange": lowerHalf(subnet).String(), "Gateway": firstHost(subnet).String(),
				// The top of Docker's half is kept for the stack's VM nodes (vmnet.go).
				"AuxiliaryAddresses": vmAuxAddresses(subnet),
			}}},
		})
		if err != nil {
			return err
		}
		if resp.StatusCode == 201 {
			drain(resp)
			return nil
		}
		err = errBody("create network", resp) // reads the body for Docker's message, so it is not drained first
		// Another user took it between the look and the create: look further.
		if strings.Contains(err.Error(), "overlaps") {
			avoid = append(avoid, subnet)
			continue
		}
		return err
	}
	return fmt.Errorf("%w: ten free ranges were each taken before %s could be created", errNoSubnet, name)
}

// cidrList is a list of ranges for a message.
func cidrList(ns []*net.IPNet) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.String())
	}
	return strings.Join(out, ", ")
}

// NetworkRemove deletes a network (best-effort).
func (d *Docker) NetworkRemove(ctx context.Context, name string) {
	resp, err := d.do(ctx, "DELETE", "/networks/"+url.PathEscape(name), nil)
	if err == nil {
		drain(resp)
	}
}

// ContainerByName returns the id of a container with the exact name, if any.
func (d *Docker) ContainerByName(ctx context.Context, name string) (string, bool, error) {
	filters := `{"name":["^/` + name + `$"]}`
	resp, err := d.do(ctx, "GET", "/containers/json?all=true&filters="+url.QueryEscape(filters), nil)
	if err != nil {
		return "", false, err
	}
	if resp.StatusCode != 200 {
		return "", false, errBody("list containers", resp)
	}
	var arr []struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(drain(resp), &arr); err != nil {
		return "", false, err
	}
	if len(arr) > 0 {
		return arr[0].ID, true, nil
	}
	return "", false, nil
}

// ContainersByNamePrefix lists the ids of all containers (running or not) whose
// name starts with prefix. Docker's `name` filter is a regex match on the full
// name, so "^/<prefix>" anchors it. Used by teardown to sweep containers a
// cancelled provisioner created but never recorded against its deployment row.
func (d *Docker) ContainersByNamePrefix(ctx context.Context, prefix string) ([]string, error) {
	filters := `{"name":["^/` + prefix + `"]}`
	resp, err := d.do(ctx, "GET", "/containers/json?all=true&filters="+url.QueryEscape(filters), nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, errBody("list containers", resp)
	}
	var arr []struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(drain(resp), &arr); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(arr))
	for _, c := range arr {
		ids = append(ids, c.ID)
	}
	return ids, nil
}

// EnsureImage makes repo:tag available locally *for platform*.
//
// ImageExists is platform-blind: a cached image may carry only another platform's
// manifest — e.g. a multi-arch image (Keycloak, SeaweedFS, Valkey) pulled implicitly
// on an arm64 host before we started passing a platform. Skipping the pull because
// "the image exists" then makes containers/create?platform=… fail with
//
//	image with reference <ref> was found but does not provide the specified platform
//
// So always attempt the pull: it is cheap when the manifest is already present (the
// daemon answers "Image is up to date"). If the pull fails but some image is cached,
// fall back to it, so an air-gapped host that pre-seeded its images still deploys.
func (d *Docker) EnsureImage(ctx context.Context, repo, tag, platform string) error {
	if err := d.ImagePull(ctx, repo, tag, platform); err != nil {
		if ok, _ := d.ImageExists(ctx, repo+":"+tag); ok {
			return nil
		}
		return err
	}
	return nil
}

// ImageRemove untags a local image reference (best-effort — a missing reference, or one still
// referenced by an existing container, is not an error). Used before a platform-pinned pull to
// clear a stale wrong-platform copy: under the containerd image store (the default on modern
// Docker Desktop, including Apple Silicon), a single tag can hold *multiple* platform variants at
// once, and a container create that omits `platform` (as k3d's own does — see k3d.go) then always
// resolves to the host's native architecture, not whichever variant was pulled most recently.
// Removing the tag first guarantees only the platform we are about to pull is cached, so the next
// platform-blind create has nothing to be ambiguous about. Verified live against
// /var/run/docker.sock: with both linux/amd64 and linux/arm64 cached under the same tag, `docker
// create` (no --platform) picks the host's arch regardless of pull order; with only one variant
// cached, it picks that one even when it does not match the host.
func (d *Docker) ImageRemove(ctx context.Context, ref string) {
	resp, err := d.do(ctx, "DELETE", "/images/"+ref+"?force=true", nil)
	if err == nil {
		drain(resp)
	}
}

// ContainerSpec describes a container to create.
type ContainerSpec struct {
	Name       string
	Image      string
	Hostname   string
	Cmd        []string // override the image command (empty = image default)
	Env        []string
	Network    string
	Aliases    []string
	Privileged bool
	// CgroupnsPrivate gives a privileged container its own cgroup namespace instead of the
	// host's. Every other systemd node shares the host cgroupns with /sys/fs/cgroup bound in,
	// which is enough for systemd. A Kubernetes node is different: its kubelet creates
	// kubepods.slice at the root of the cgroup tree it sees, which under the host cgroupns
	// is the Docker host's own root — the pods then escape the container's CPU and memory
	// limits, every such node on the daemon shares one kubepods.slice, and the slice
	// outlives the container. In a private cgroupns the root is the container's own cgroup,
	// which Docker mounts read-write at /sys/fs/cgroup for a privileged container. The image
	// must not declare VOLUME /sys/fs/cgroup, or that volume hides the mount (see
	// images/kubeadm.Dockerfile). Docker-only; the Vagrant engine ignores it.
	CgroupnsPrivate bool
	PublishPort     int       // container TCP port to publish to an auto-assigned host port (0 = none)
	PublishPorts    []int     // additional container TCP ports to publish (auto-assigned host ports)
	PublishMap      []PortMap // explicit container→host TCP publishes (HostPort 0 = auto-assign)
	DNS             []string  // resolv.conf nameservers (empty = Docker default embedded DNS)
	DNSSearch       []string  // resolv.conf search domains
	// ExtraHosts adds /etc/hosts entries ("name:ip", or "name:host-gateway" for
	// the Docker host itself). Needed by node types that may be pointed at a
	// database outside the stack — see provisionStockSim, which sets
	// host.docker.internal so a database running on the host is reachable by
	// name. Docker-only; the Vagrant engine ignores it.
	ExtraHosts []string
	// NoRestart drops the default "unless-stopped" restart policy. Set it for
	// throwaway containers that are expected to exit — without it a container
	// whose command fails restart-loops, and anything trying to Exec into it
	// races the restart (found live via handleStockSimTest).
	NoRestart   bool
	AutoRemove  bool     // the engine removes it when it ends, also when nobody is left to do so
	IPv4Address string   // static IPv4 on Network (empty = auto-assign)
	Binds       []string // extra bind mounts ("src:dst[:mode]"), e.g. the docker socket
	// Platform selects the manifest-list entry when the image is a multi-arch
	// index ("linux/amd64"). Empty = let the daemon use the image's own platform,
	// which is right for the arch-tagged dbcanvas-systemd:* images we build
	// locally. Set it for pulled images. See platformAMD64 / pullPlatform.
	Platform string
	// CPUs / MemoryMB size the node: a Vagrant VM's vb.cpus/vb.memory, or a Docker
	// container's --cpus/--memory. 0 → Vagrant's engine default / no Docker limit.
	// Set from the design node via applyVMSize.
	CPUs     int
	MemoryMB int
	// Per-node disk throttling → `docker run --device-read-bps/--device-write-bps`,
	// in bytes/sec. 0 = no limit. DevicePath is the host block device the limits
	// apply to; empty means "the device backing the Docker root", resolved at create
	// time (see blkio.go). Docker-only — the Vagrant engine has no blk-throttle
	// equivalent and ignores these. Set from the design node via applyVMSize.
	DeviceReadBPS  int64
	DeviceWriteBPS int64
	DevicePath     string
	// SELinux is the mode a VM runs SELinux in ("enforcing", "permissive"); Docker ignores it.
	SELinux string
	// DatabaseCores says the node is a database server whose crash cores its VM should keep
	// (limaDatabaseCores); Docker ignores it: a container has the Docker host's kernel.
	DatabaseCores bool
	// StopTimeout is how many seconds a stop or restart gives the container's systemd before
	// Docker kills it; 0 is systemdStopTimeout for a node built on the dbcanvas-systemd images, and
	// Docker's default (10) for any other.
	StopTimeout int
}

// systemdStopTimeout is how long a stop or restart gives a node on the dbcanvas-systemd images to
// shut its services down cleanly: what its VM gives them (lima.go), and well past what a database
// with a large buffer pool or a Galera member leaving its cluster takes.
const systemdStopTimeout = 120

// PortMap publishes a container TCP port to a specific host port (HostPort 0
// lets Docker pick a free ephemeral one).
type PortMap struct {
	ContainerPort int
	HostPort      int
	// Auto marks a HostPort DBCanvas chose (and saved, for a stable URL) rather than
	// one a user asked for: if another node or a host process holds it now, a new one
	// is chosen instead of failing (hostports.go). The node reads back what it got.
	Auto bool
}

// ContainerCreate creates a container and returns its id.
func (d *Docker) ContainerCreate(ctx context.Context, spec ContainerSpec) (string, error) {
	if d.portGuard != nil {
		if err := d.portGuard(ctx, &spec); err != nil {
			return "", fmt.Errorf("container %s: %w", spec.Name, err)
		}
	}
	restart := "unless-stopped"
	if spec.NoRestart {
		restart = "no"
	}
	host := map[string]any{
		"Privileged":    spec.Privileged,
		"RestartPolicy": map[string]any{"Name": restart},
	}
	if spec.Privileged {
		// systemd as PID 1 needs the host cgroup namespace, a writable cgroup
		// mount (verified on cgroup v2 hosts), and tmpfs for /run + /run/lock.
		// Non-systemd images (e.g. PMM, which runs unprivileged as UID 1000)
		// must NOT get a root-owned /run tmpfs — it blocks their own startup
		// from creating runtime dirs like /run/postgresql.
		if spec.CgroupnsPrivate {
			host["CgroupnsMode"] = "private"
		} else {
			host["CgroupnsMode"] = "host"
			host["Binds"] = []string{"/sys/fs/cgroup:/sys/fs/cgroup:rw"}
		}
		host["Tmpfs"] = map[string]string{"/run": "", "/run/lock": ""}
	}
	body := map[string]any{
		"Image":    spec.Image,
		"Hostname": spec.Hostname,
		"Env":      spec.Env,
	}
	stop := spec.StopTimeout
	if stop == 0 {
		if _, _, _, ok := systemdImageParts(spec.Image); ok {
			// A database node's systemd needs longer than Docker's 10 s: PXC alone waits 10 s after
			// a shutdown request before it starts shutting down, so a stop or restart at the default
			// killed every member mid-shutdown and its next start had to recover.
			stop = systemdStopTimeout
		}
	}
	if stop > 0 {
		body["StopTimeout"] = stop
	}
	if len(spec.Cmd) > 0 {
		body["Cmd"] = spec.Cmd
	}
	if spec.Network != "" {
		host["NetworkMode"] = spec.Network
	}
	// "container:<id>" is that container's network, which has no endpoint of its own.
	if spec.Network != "" && !strings.HasPrefix(spec.Network, "container:") {
		endpoint := map[string]any{"Aliases": spec.Aliases}
		if spec.IPv4Address != "" {
			endpoint["IPAMConfig"] = map[string]any{"IPv4Address": spec.IPv4Address}
		}
		body["NetworkingConfig"] = map[string]any{
			"EndpointsConfig": map[string]any{spec.Network: endpoint},
		}
	}
	if len(spec.Binds) > 0 {
		existing, _ := host["Binds"].([]string)
		host["Binds"] = append(existing, spec.Binds...)
	}
	if len(spec.DNS) > 0 {
		host["Dns"] = spec.DNS
	}
	if len(spec.DNSSearch) > 0 {
		host["DnsSearch"] = spec.DNSSearch
	}
	if spec.AutoRemove {
		host["AutoRemove"] = true
	}
	if len(spec.ExtraHosts) > 0 {
		host["ExtraHosts"] = spec.ExtraHosts
	}
	// Per-node sizing (applyVMSize) → the API equivalents of `docker run --cpus/--memory`.
	// Zero = unset, i.e. the daemon default of no limit, which is what stacks designed
	// before these fields existed keep getting.
	if spec.CPUs > 0 {
		host["NanoCpus"] = int64(spec.CPUs) * 1e9
	}
	if spec.MemoryMB > 0 {
		memBytes := int64(spec.MemoryMB) * (1 << 20)
		host["Memory"] = memBytes
		host["MemorySwap"] = memBytes // no swap headroom: the limit means what it says
	}
	// Disk throttling. Both limits target the same device, so resolve it once. A
	// failure here fails the create rather than silently leaving the node unthrottled:
	// a node whose disk limit wasn't applied is not the node the design asked for.
	if spec.DeviceReadBPS > 0 || spec.DeviceWriteBPS > 0 {
		dev, err := d.throttleDeviceFor(ctx, spec.Image, spec.DevicePath)
		if err != nil {
			return "", fmt.Errorf("container %s: disk rate limit: %w", spec.Name, err)
		}
		if spec.DeviceReadBPS > 0 {
			host["BlkioDeviceReadBps"] = []map[string]any{{"Path": dev.Path, "Rate": spec.DeviceReadBPS}}
		}
		if spec.DeviceWriteBPS > 0 {
			host["BlkioDeviceWriteBps"] = []map[string]any{{"Path": dev.Path, "Rate": spec.DeviceWriteBPS}}
		}
	}
	ports := spec.PublishPorts
	if spec.PublishPort > 0 {
		ports = append([]int{spec.PublishPort}, ports...)
	}
	if len(ports) > 0 || len(spec.PublishMap) > 0 {
		// Every published port is bound to CONTAINER_BIND_IP on the host (default
		// 127.0.0.1 = loopback only), not Docker's default 0.0.0.0, so exported DB /
		// admin ports aren't exposed on the LAN unless explicitly configured.
		bindIP := envOr("CONTAINER_BIND_IP", "127.0.0.1")
		exposed := map[string]any{}
		bindings := map[string]any{}
		for _, p := range ports {
			port := fmt.Sprintf("%d/tcp", p)
			exposed[port] = map[string]any{}
			// empty HostPort → Docker assigns a free ephemeral host port.
			bindings[port] = []map[string]string{{"HostIp": bindIP, "HostPort": ""}}
		}
		for _, m := range spec.PublishMap {
			port := fmt.Sprintf("%d/tcp", m.ContainerPort)
			exposed[port] = map[string]any{}
			hp := ""
			if m.HostPort > 0 {
				hp = fmt.Sprintf("%d", m.HostPort)
			}
			bindings[port] = []map[string]string{{"HostIp": bindIP, "HostPort": hp}}
		}
		body["ExposedPorts"] = exposed
		host["PortBindings"] = bindings
	}
	body["HostConfig"] = host

	q := url.Values{"name": {spec.Name}}
	if spec.Platform != "" {
		q.Set("platform", spec.Platform)
	}
	resp, err := d.do(ctx, "POST", "/containers/create?"+q.Encode(), body)
	if err != nil {
		return "", err
	}
	// An image this host does not have yet is pulled, and the create tried once more.
	if resp.StatusCode == 404 && d.pullMissing != nil && ownImage(spec.Image) {
		cerr := errBody("create container", resp)
		if !strings.Contains(strings.ToLower(cerr.Error()), "no such image") {
			return "", cerr
		}
		if err := d.pullMissing(ctx, spec.Image); err != nil {
			return "", fmt.Errorf("container %s: %w", spec.Name, err)
		}
		if resp, err = d.do(ctx, "POST", "/containers/create?"+q.Encode(), body); err != nil {
			return "", err
		}
	}
	if resp.StatusCode != 201 {
		return "", errBody("create container", resp)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	if spec.Privileged && d.emulatesAmd64(ctx, spec) {
		if err := d.relaxJournaldForEmulation(ctx, out.ID); err != nil {
			log.Printf("container %s: could not relax journald's sandbox for emulation: %v", spec.Name, err)
		}
	}
	return out.ID, nil
}

// emulatesAmd64 reports whether a container would run an amd64 image under
// emulation on an arm64 Docker host (QEMU, or Rosetta on Apple Silicon).
func (d *Docker) emulatesAmd64(ctx context.Context, spec ContainerSpec) bool {
	amd64 := spec.Platform == "linux/amd64" || strings.Contains(spec.Image, "-amd64-")
	if !amd64 {
		return false
	}
	ha := d.HostArch(ctx)
	return strings.Contains(ha, "arm") || strings.Contains(ha, "aarch64")
}

// journaldEmulationDropIn clears the systemd-journald sandboxing that kills it
// under emulation: the translator needs writable-then-executable memory
// (MemoryDenyWriteExecute) and makes syscalls a native-only SystemCallFilter
// refuses. Without it journald dumps core on every boot of an emulated systemd
// node (a 435 MB /core each time) and the journal stays empty. The Intranet's
// daemons and Valkey get the same treatment when they start; journald has to
// have it before the container first boots, so it goes in at create.
const journaldEmulationDropIn = `[Service]
MemoryDenyWriteExecute=no
SystemCallFilter=
SystemCallArchitectures=
`

func (d *Docker) relaxJournaldForEmulation(ctx context.Context, id string) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	now := time.Now()
	if err := tw.WriteHeader(&tar.Header{Name: "systemd-journald.service.d/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: now}); err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "systemd-journald.service.d/10-dbcanvas-emulation.conf", Mode: 0o644, ModTime: now, Size: int64(len(journaldEmulationDropIn))}); err != nil {
		return err
	}
	if _, err := tw.Write([]byte(journaldEmulationDropIn)); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "PUT", "http://docker/containers/"+id+"/archive?path="+url.QueryEscape("/etc/systemd/system"), &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode != 200 {
		return errBody("copy journald drop-in", resp)
	}
	return nil
}

func (d *Docker) simple(ctx context.Context, method, path, action string, okCodes ...int) error {
	resp, err := d.do(ctx, method, path, nil)
	if err != nil {
		return err
	}
	for _, c := range okCodes {
		if resp.StatusCode == c {
			drain(resp)
			return nil
		}
	}
	// errBody reads the body for Docker's message; draining it first lost the one
	// line that says why (a start failing on "address already in use" read "(500)").
	return errBody(action, resp)
}

func (d *Docker) ContainerStart(ctx context.Context, id string) error {
	return d.simple(ctx, "POST", "/containers/"+id+"/start", "start", 204, 304)
}

// ContainerStop and ContainerRestart give the container's systemd the container's own stop
// timeout (StopTimeout at create, else Docker's 10 s) to stop its services cleanly before Docker
// kills it — a node's database included, which a kill leaves to crash recovery.
func (d *Docker) ContainerStop(ctx context.Context, id string) error {
	return d.simple(ctx, "POST", "/containers/"+id+"/stop", "stop", 204, 304)
}

func (d *Docker) ContainerKill(ctx context.Context, id string) error {
	return d.simple(ctx, "POST", "/containers/"+id+"/kill", "kill", 204)
}

func (d *Docker) ContainerRestart(ctx context.Context, id string) error {
	return d.simple(ctx, "POST", "/containers/"+id+"/restart", "restart", 204)
}

// ContainerRemove force-removes a container and its anonymous volumes (best-effort).
// Named volumes (e.g. the PMM /srv data volume) are NOT removed by this.
func (d *Docker) ContainerRemove(ctx context.Context, id string) {
	resp, err := d.do(ctx, "DELETE", "/containers/"+id+"?force=true&v=true", nil)
	if err == nil {
		drain(resp)
	}
}

// VolumeCreate ensures a named Docker volume exists (idempotent — creating one that
// already exists returns it). Used to persist a container's data across recreate (e.g.
// PMM's /srv survives an upgrade that recreates the container).
func (d *Docker) VolumeCreate(ctx context.Context, name string) error {
	resp, err := d.do(ctx, "POST", "/volumes/create", map[string]any{"Name": name})
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode != 201 {
		return errBody("create volume", resp)
	}
	return nil
}

// VolumeRemove force-deletes a named volume (best-effort). A no-op if it doesn't exist.
// Used to clean up persistent data volumes (e.g. PMM's /srv) when a stack is destroyed.
func (d *Docker) VolumeRemove(ctx context.Context, name string) {
	resp, err := d.do(ctx, "DELETE", "/volumes/"+name+"?force=true", nil)
	if err == nil {
		drain(resp)
	}
}

// ContainerState returns the running state string (e.g. "running", "exited").
func (d *Docker) ContainerState(ctx context.Context, id string) (string, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+id+"/json", nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", errBody("inspect", resp)
	}
	var out struct {
		State struct {
			Status string `json:"Status"`
		} `json:"State"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	return out.State.Status, nil
}

// ContainerPort returns the host port a container port (e.g. "80/tcp") is
// published on, or "" if not published.
func (d *Docker) ContainerPort(ctx context.Context, id, portProto string) (string, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+id+"/json", nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", errBody("inspect", resp)
	}
	var out struct {
		NetworkSettings struct {
			Ports map[string][]struct {
				HostPort string `json:"HostPort"`
			} `json:"Ports"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	if b := out.NetworkSettings.Ports[portProto]; len(b) > 0 {
		return b[0].HostPort, nil
	}
	return "", nil
}

// ContainerPorts returns every published TCP port of one container as
// containerPort → hostPort. Unlike ContainerPort it needs no advance knowledge
// of what the node exposes, which is what the SSH tunnel command needs: it
// forwards whatever this node happens to publish (see sshforward.go).
func (d *Docker) ContainerPorts(ctx context.Context, id string) (map[int]int, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+id+"/json", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, errBody("inspect", resp)
	}
	var out struct {
		NetworkSettings struct {
			Ports map[string][]struct {
				HostPort string `json:"HostPort"`
			} `json:"Ports"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return nil, err
	}
	ports := map[int]int{}
	for key, binds := range out.NetworkSettings.Ports {
		port, proto, _ := strings.Cut(key, "/")
		// An exposed-but-unpublished port has an empty binding list; it is
		// reachable only inside the stack network, so there is nothing to tunnel.
		if proto != "tcp" || len(binds) == 0 {
			continue
		}
		cp, err1 := strconv.Atoi(port)
		hp, err2 := strconv.Atoi(binds[0].HostPort)
		if err1 != nil || err2 != nil || hp == 0 {
			continue
		}
		ports[cp] = hp
	}
	return ports, nil
}

// ListPublishedPorts returns a map of published host TCP port → container name
// across all containers, used to detect host-port conflicts before deploy.
func (d *Docker) ListPublishedPorts(ctx context.Context) (map[int]string, error) {
	resp, err := d.do(ctx, "GET", "/containers/json?all=true", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, errBody("list containers", resp)
	}
	var arr []struct {
		Names []string `json:"Names"`
		Ports []struct {
			PublicPort int    `json:"PublicPort"`
			Type       string `json:"Type"`
		} `json:"Ports"`
	}
	if err := json.Unmarshal(drain(resp), &arr); err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, c := range arr {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		for _, p := range c.Ports {
			if p.PublicPort > 0 && p.Type == "tcp" {
				out[p.PublicPort] = name
			}
		}
	}
	return out, nil
}

// ContainerIP returns a container's IPv4 address on the given network, or "" if
// it is not attached / has no address yet.
func (d *Docker) ContainerIP(ctx context.Context, id, network string) (string, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+id+"/json", nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", errBody("inspect", resp)
	}
	var out struct {
		NetworkSettings struct {
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	if n, ok := out.NetworkSettings.Networks[network]; ok {
		return n.IPAddress, nil
	}
	return "", nil
}

// PublishedPort is a container publishing a host port, as the browser proxy
// (browse.go) needs it: who it is, and which of its own ports is behind the host one.
type PublishedPort struct {
	ContainerID   string
	Name          string
	ContainerPort int
}

// ContainerByHostPort finds the running container that publishes hostPort (TCP).
func (d *Docker) ContainerByHostPort(ctx context.Context, hostPort int) (PublishedPort, bool, error) {
	filters := fmt.Sprintf(`{"publish":["%d/tcp"],"status":["running"]}`, hostPort)
	resp, err := d.do(ctx, "GET", "/containers/json?filters="+url.QueryEscape(filters), nil)
	if err != nil {
		return PublishedPort{}, false, err
	}
	if resp.StatusCode != 200 {
		return PublishedPort{}, false, errBody("list containers", resp)
	}
	var out []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
		Ports []struct {
			PrivatePort int    `json:"PrivatePort"`
			PublicPort  int    `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return PublishedPort{}, false, err
	}
	for _, c := range out {
		for _, p := range c.Ports {
			if p.PublicPort == hostPort && p.Type == "tcp" {
				name := ""
				if len(c.Names) > 0 {
					name = strings.TrimPrefix(c.Names[0], "/")
				}
				return PublishedPort{ContainerID: c.ID, Name: name, ContainerPort: p.PrivatePort}, true, nil
			}
		}
	}
	return PublishedPort{}, false, nil
}

// NetworkSubnet returns the IPv4 CIDR of a user-defined network (e.g.
// "172.20.0.0/16"), or "" if it has no IPAM subnet.
func (d *Docker) NetworkSubnet(ctx context.Context, name string) (string, error) {
	resp, err := d.do(ctx, "GET", "/networks/"+url.PathEscape(name), nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", errBody("inspect network", resp)
	}
	var out struct {
		IPAM struct {
			Config []struct {
				Subnet string `json:"Subnet"`
			} `json:"Config"`
		} `json:"IPAM"`
	}
	if err := json.Unmarshal(drain(resp), &out); err != nil {
		return "", err
	}
	for _, c := range out.IPAM.Config {
		if strings.Contains(c.Subnet, ".") { // IPv4 only
			return c.Subnet, nil
		}
	}
	return "", nil
}

// ExecResult captures a non-TTY exec's output and exit code.
type ExecResult struct {
	Stdout string
	Stderr string
	Code   int
}

// Exec runs a command in a container as its default user, capturing
// stdout/stderr and the exit code.
func (d *Docker) Exec(ctx context.Context, id string, cmd []string, env []string) (ExecResult, error) {
	return d.ExecAs(ctx, id, "", cmd, env)
}

// ExecAs is Exec with an explicit user (e.g. "0" for root, needed to edit
// root-owned files inside images that run as an unprivileged user).
func (d *Docker) ExecAs(ctx context.Context, id, user string, cmd []string, env []string) (ExecResult, error) {
	create := map[string]any{
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          false,
		"Cmd":          cmd,
	}
	if user != "" {
		create["User"] = user
	}
	if len(env) > 0 {
		create["Env"] = env
	}
	resp, err := d.do(ctx, "POST", "/containers/"+id+"/exec", create)
	if err != nil {
		return ExecResult{}, err
	}
	if resp.StatusCode != 201 {
		return ExecResult{}, errBody("exec create", resp)
	}
	var ec struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(drain(resp), &ec); err != nil {
		return ExecResult{}, err
	}

	resp, err = d.do(ctx, "POST", "/exec/"+ec.ID+"/start", map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		return ExecResult{}, err
	}
	if resp.StatusCode != 200 {
		return ExecResult{}, errBody("exec start", resp)
	}
	stdout, stderr := demuxStream(resp.Body)
	resp.Body.Close()

	// fetch exit code
	resp, err = d.do(ctx, "GET", "/exec/"+ec.ID+"/json", nil)
	if err != nil {
		return ExecResult{}, err
	}
	var info struct {
		ExitCode int `json:"ExitCode"`
	}
	json.Unmarshal(drain(resp), &info)
	return ExecResult{Stdout: string(stdout), Stderr: string(stderr), Code: info.ExitCode}, nil
}

// ExecInput runs a command with data piped to its stdin, capturing stdout/stderr and the
// exit code. Used for payloads that would exceed the argv size limit if passed via -c.
func (d *Docker) ExecInput(ctx context.Context, id, user string, cmd, env []string, stdin []byte) (ExecResult, error) {
	create := map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true,
		"Tty": false, "Cmd": cmd,
	}
	if user != "" {
		create["User"] = user
	}
	if len(env) > 0 {
		create["Env"] = env
	}
	resp, err := d.do(ctx, "POST", "/containers/"+id+"/exec", create)
	if err != nil {
		return ExecResult{}, err
	}
	if resp.StatusCode != 201 {
		return ExecResult{}, errBody("exec create", resp)
	}
	var ec struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(drain(resp), &ec); err != nil {
		return ExecResult{}, err
	}

	conn, err := dialDocker(context.Background(), d.Endpoint())
	if err != nil {
		return ExecResult{}, err
	}
	defer conn.Close()
	// The connection is a raw one, which no context ends: a command that hangs (a client of a
	// server that does not answer) would hold its caller for as long as it hangs.
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	body := `{"Detach":false,"Tty":false}`
	req := "POST /exec/" + ec.ID + "/start HTTP/1.1\r\n" +
		"Host: docker\r\nContent-Type: application/json\r\n" +
		"Connection: Upgrade\r\nUpgrade: tcp\r\n" +
		fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)) + body
	if _, err := conn.Write([]byte(req)); err != nil {
		return ExecResult{}, errors.Join(ctx.Err(), err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		return ExecResult{}, errors.Join(ctx.Err(), err)
	}
	if !strings.Contains(statusLine, " 101") && !strings.Contains(statusLine, " 200") {
		return ExecResult{}, fmt.Errorf("exec start: unexpected status %q", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return ExecResult{}, errors.Join(ctx.Err(), err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	// Write the payload, then half-close stdin so the process sees EOF and runs.
	if _, err := conn.Write(stdin); err != nil {
		return ExecResult{}, err
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		uc.CloseWrite()
	}
	stdout, stderr := demuxStream(br)
	if err := ctx.Err(); err != nil {
		return ExecResult{}, err
	}

	resp, err = d.do(ctx, "GET", "/exec/"+ec.ID+"/json", nil)
	if err != nil {
		return ExecResult{}, err
	}
	var info struct {
		ExitCode int `json:"ExitCode"`
	}
	json.Unmarshal(drain(resp), &info)
	return ExecResult{Stdout: string(stdout), Stderr: string(stderr), Code: info.ExitCode}, nil
}

// ContainerInfo is a lightweight listing entry for a managed container.
type ContainerInfo struct {
	ID    string
	Name  string
	State string // running | exited | …
}

// ListManaged returns this installation's stack containers.
//
// Two naming schemes, because a stack has two kinds of container. Nearly all of them
// this app creates and names itself (dbcanvas-<stackID>-<node>). The exception is a K3D
// frame: k3d creates those, and names them k3d-<frame>-s<stackID>-server-0 — so matching
// the dbcanvas- prefix alone silently left every k3s node and load balancer out of the
// dashboard, which is the one caller of this. See k3dStackIDFromContainer.
func (d *Docker) ListManaged(ctx context.Context) ([]ContainerInfo, error) {
	resp, err := d.do(ctx, "GET", "/containers/json?all=true", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, errBody("list containers", resp)
	}
	var arr []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
		State string   `json:"State"`
	}
	if err := json.Unmarshal(drain(resp), &arr); err != nil {
		return nil, err
	}
	out := []ContainerInfo{}
	for _, c := range arr {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		// A stack container of this installation: <instance>-<stackID>-… (instance.go). Transient
		// helpers and other installations' containers are not.
		_, ours := stackIDFromInstanceName(name)
		if !ours {
			// A K3D frame's containers, which carry k3d's naming rather than ours. The
			// stack scope in the name is what keeps a hand-made k3d cluster out.
			if _, ok := k3dStackIDFromContainer(name); !ok {
				continue
			}
		}
		out = append(out, ContainerInfo{ID: c.ID, Name: name, State: c.State})
	}
	return out, nil
}

// ContainerStat is a one-shot resource sample for a running container. Net/block counters
// are cumulative since container start; callers diff consecutive samples to derive rates.
type ContainerStat struct {
	CPUPercent float64 `json:"cpuPercent"`
	MemUsed    int64   `json:"memUsed"`
	MemLimit   int64   `json:"memLimit"`
	MemPercent float64 `json:"memPercent"`
	NetRx      int64   `json:"netRx"`
	NetTx      int64   `json:"netTx"`
	BlkRead    int64   `json:"blkRead"`
	BlkWrite   int64   `json:"blkWrite"`
}

// ContainerStats fetches a single (non-streaming) resource sample. With stream=false the
// daemon includes precpu_stats, so CPU% is computed against the previous cycle.
func (d *Docker) ContainerStats(ctx context.Context, id string) (ContainerStat, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+id+"/stats?stream=false", nil)
	if err != nil {
		return ContainerStat{}, err
	}
	if resp.StatusCode != 200 {
		return ContainerStat{}, errBody("container stats", resp)
	}
	var s struct {
		CPU struct {
			CPUUsage struct {
				Total int64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemUsage int64 `json:"system_cpu_usage"`
			OnlineCPUs  int   `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPU struct {
			CPUUsage struct {
				Total int64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemUsage int64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		Memory struct {
			Usage int64            `json:"usage"`
			Limit int64            `json:"limit"`
			Stats map[string]int64 `json:"stats"`
		} `json:"memory_stats"`
		Networks map[string]struct {
			RxBytes int64 `json:"rx_bytes"`
			TxBytes int64 `json:"tx_bytes"`
		} `json:"networks"`
		Blkio struct {
			IoServiceBytes []struct {
				Op    string `json:"op"`
				Value int64  `json:"value"`
			} `json:"io_service_bytes_recursive"`
		} `json:"blkio_stats"`
	}
	if err := json.Unmarshal(drain(resp), &s); err != nil {
		return ContainerStat{}, err
	}
	var out ContainerStat
	cpuDelta := float64(s.CPU.CPUUsage.Total - s.PreCPU.CPUUsage.Total)
	sysDelta := float64(s.CPU.SystemUsage - s.PreCPU.SystemUsage)
	cpus := float64(s.CPU.OnlineCPUs)
	if cpus == 0 {
		cpus = 1
	}
	if cpuDelta > 0 && sysDelta > 0 {
		out.CPUPercent = (cpuDelta / sysDelta) * cpus * 100
	}
	// Used = usage minus reclaimable page cache (cgroup v2 inactive_file / v1 cache).
	used := s.Memory.Usage
	if v, ok := s.Memory.Stats["inactive_file"]; ok {
		used -= v
	} else if v, ok := s.Memory.Stats["cache"]; ok {
		used -= v
	}
	if used < 0 {
		used = 0
	}
	out.MemUsed, out.MemLimit = used, s.Memory.Limit
	if s.Memory.Limit > 0 {
		out.MemPercent = float64(used) / float64(s.Memory.Limit) * 100
	}
	for _, n := range s.Networks {
		out.NetRx += n.RxBytes
		out.NetTx += n.TxBytes
	}
	for _, b := range s.Blkio.IoServiceBytes {
		switch {
		case strings.EqualFold(b.Op, "read"):
			out.BlkRead += b.Value
		case strings.EqualFold(b.Op, "write"):
			out.BlkWrite += b.Value
		}
	}
	return out, nil
}

// demuxStream splits Docker's multiplexed stdout/stderr stream (8-byte frame
// headers: [type][000][big-endian size]).
func demuxStream(r io.Reader) (stdout, stderr []byte) {
	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			break
		}
		n := binary.BigEndian.Uint32(hdr[4:8])
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			break
		}
		if hdr[0] == 2 {
			stderr = append(stderr, buf...)
		} else {
			stdout = append(stdout, buf...)
		}
	}
	return
}

// CopyFile writes a single file into a container at dir (e.g. "/tmp") via the
// archive endpoint.
func (d *Docker) CopyFile(ctx context.Context, id, dir, name string, mode int64, content []byte) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	// ModTime must be current: tools that decide whether a file changed by its
	// mtime (e.g. bind's `rndc reload` for zone files) would otherwise see a
	// zero/epoch timestamp every time and skip reloading.
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, ModTime: time.Now(), Size: int64(len(content))}); err != nil {
		return err
	}
	if _, err := tw.Write(content); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "PUT",
		"http://docker/containers/"+id+"/archive?path="+url.QueryEscape(dir), &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := d.http.Do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return errBody("copy archive", resp) // reads the body for Docker's message, so it is not drained first
	}
	drain(resp)
	return nil
}

// WaitSystemd polls until systemd reports the system is up (running/degraded)
// or the timeout elapses.
func (d *Docker) WaitSystemd(ctx context.Context, id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := d.Exec(ctx, id, []string{"systemctl", "is-system-running"}, nil)
		if err == nil {
			switch strings.TrimSpace(res.Stdout) {
			case "running", "degraded":
				return nil
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("systemd did not become ready within %s", timeout)
}

// ExecConn is a hijacked interactive (TTY) exec stream plus its exec id.
type ExecConn struct {
	r      *bufio.Reader
	c      net.Conn
	ExecID string
}

func (e *ExecConn) Read(p []byte) (int, error)  { return e.r.Read(p) }
func (e *ExecConn) Write(p []byte) (int, error) { return e.c.Write(p) }
func (e *ExecConn) Close() error                { return e.c.Close() }

// HijackExec creates a TTY exec in the container and returns the raw
// bidirectional stream (used to bridge a browser terminal). With Tty:true the
// stream is *not* multiplexed — it is raw pty bytes both ways.
func (d *Docker) HijackExec(ctx context.Context, containerID string, cmd, env []string, user string) (*ExecConn, error) {
	create := map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true,
		"Tty": true, "Cmd": cmd,
	}
	if len(env) > 0 {
		create["Env"] = env
	}
	if user != "" {
		create["User"] = user
	}
	resp, err := d.do(ctx, "POST", "/containers/"+containerID+"/exec", create)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 201 {
		return nil, errBody("exec create", resp)
	}
	var ec struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(drain(resp), &ec); err != nil {
		return nil, err
	}

	conn, err := dialDocker(context.Background(), d.Endpoint())
	if err != nil {
		return nil, err
	}
	body := `{"Detach":false,"Tty":true}`
	req := "POST /exec/" + ec.ID + "/start HTTP/1.1\r\n" +
		"Host: docker\r\n" +
		"Content-Type: application/json\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: tcp\r\n" +
		fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)) + body
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	// read status line + headers (until blank line); accept 101 or 200
	statusLine, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		return nil, err
	}
	if !strings.Contains(statusLine, " 101") && !strings.Contains(statusLine, " 200") {
		conn.Close()
		return nil, fmt.Errorf("exec start: unexpected status %q", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	return &ExecConn{r: br, c: conn, ExecID: ec.ID}, nil
}

// ResizeExec sets the TTY size for an exec session.
func (d *Docker) ResizeExec(ctx context.Context, execID string, w, h int) error {
	path := fmt.Sprintf("/exec/%s/resize?w=%d&h=%d", execID, w, h)
	resp, err := d.do(ctx, "POST", path, nil)
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}

// pinnedHostPorts lists, for every container (running or not) whose name starts with
// prefix, the host ports it is pinned to — explicit bindings only; a binding Docker
// fills in at each start is nobody's to keep.
func (d *Docker) pinnedHostPorts(ctx context.Context, prefix string) (map[string][]int, error) {
	filters := `{"name":["^/` + prefix + `"]}`
	resp, err := d.do(ctx, "GET", "/containers/json?all=true&filters="+url.QueryEscape(filters), nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, errBody("list containers", resp)
	}
	var arr []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
	}
	if err := json.Unmarshal(drain(resp), &arr); err != nil {
		return nil, err
	}
	out := map[string][]int{}
	for _, c := range arr {
		r, err := d.do(ctx, "GET", "/containers/"+c.ID+"/json", nil)
		if err != nil {
			return nil, err
		}
		if r.StatusCode != 200 {
			drain(r)
			continue
		}
		var in struct {
			Name       string `json:"Name"`
			HostConfig struct {
				PortBindings map[string][]struct {
					HostPort string `json:"HostPort"`
				} `json:"PortBindings"`
			} `json:"HostConfig"`
		}
		if json.Unmarshal(drain(r), &in) != nil {
			continue
		}
		name := strings.TrimPrefix(in.Name, "/")
		for _, bs := range in.HostConfig.PortBindings {
			for _, b := range bs {
				if p, err := strconv.Atoi(b.HostPort); err == nil && p > 0 {
					out[name] = append(out[name], p)
				}
			}
		}
	}
	return out, nil
}
