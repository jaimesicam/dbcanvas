package main

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// pktpod.go: capturing what a Kubernetes pod sends and receives. The frames are on the pod's node,
// on the interface its address is routed to: the pod's own end of the wire, or the bridge it hangs
// on. The node's stack interface has them only wrapped in the pod network's tunnel, if at all.
//
// A k3s node is a busybox image with no bash, no package manager and no tcpdump, so its tcpdump
// runs in a container beside it that shares its network, removed when the capture ends.

const pktTapHelperKind = "pkttap"

// pktTowardScript prints the interface an address is routed to, nothing for one of the node's own.
const pktTowardScript = `ip -4 route get "$IP" 2>/dev/null | grep -v '^local' | sed -n 's/.* dev \([^ ]*\).*/\1/p' | head -1`

// pktToward is the interface of a node that leads to an address, "" when the address is its own (a
// pod on the host's network: the stack interface is the right one then).
func (a *App) pktToward(ctx context.Context, containerID, ip string) (string, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() {
		return "", fmt.Errorf("%q is not an IPv4 address", ip)
	}
	res, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"sh", "-c", pktTowardScript}, []string{"IP=" + addr.String()})
	if err != nil {
		return "", err
	}
	iface := strings.TrimSpace(res.Stdout)
	if iface != "" && !pktIfaceName.MatchString(iface) {
		return "", fmt.Errorf("could not determine the capture interface")
	}
	return iface, nil
}

// pktPrepareTap makes a tap ready to record: the interface towards the address it asked for, and
// for a k3s node the container its tcpdump runs in.
func (a *App) pktPrepareTap(ctx context.Context, t *pktTap) error {
	if t.toward != "" {
		iface, err := a.pktToward(ctx, t.containerID, t.toward)
		if err != nil {
			return err
		}
		if iface != "" {
			t.req.Iface = iface
		}
	}
	if t.NodeType != "k3d" {
		return nil
	}
	if t.req.Iface == "" {
		t.req.Iface = "eth0" // k3s nodes are always containers, on the stack network's eth0
	}
	eng := a.engCtx(ctx)
	if err := a.ensureImage(ctx, eng, k8sCollectorImage(), nil); err != nil {
		return fmt.Errorf("the image its tcpdump runs in: %w", err)
	}
	life := t.req.Seconds + int((15 * time.Minute).Seconds())
	cid, err := eng.ContainerCreate(ctx, ContainerSpec{
		Name:      helperName(pktTapHelperKind, time.Now().UnixNano()),
		Image:     k8sCollectorImage(),
		Cmd:       []string{"sleep", strconv.Itoa(life)},
		Network:   "container:" + t.containerID,
		NoRestart: true,
		Platform:  "linux/" + platformArch(),
	})
	if err != nil {
		return fmt.Errorf("create the container its tcpdump runs in: %w", err)
	}
	t.helper = cid
	if err := eng.ContainerStart(ctx, cid); err != nil {
		return fmt.Errorf("start the container its tcpdump runs in: %w", err)
	}
	t.containerID = cid
	return nil
}

// pktDropHelpers removes the containers taps ran in.
func (a *App) pktDropHelpers(ctx context.Context, c *pktCapture) {
	for _, t := range c.Taps {
		if t.helper != "" {
			a.engCtx(ctx).ContainerRemove(context.WithoutCancel(ctx), t.helper)
			t.helper = ""
		}
	}
}
