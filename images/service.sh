#!/usr/bin/env bash
#
# Build the pre-baked service images — the node and tool images whose software never varies:
#
#   dbcanvas-intranet:oraclelinux-9-<arch>   (images/intranet.Dockerfile)
#   dbcanvas-vnc:ubuntu-24.04-<arch>         (images/vnc.Dockerfile)
#   dbcanvas-k8scollector:debian-12-<arch>   (images/k8scollector.Dockerfile)
#   dbcanvas-kubeadm:ubuntu-24.04-<k8s arch> (images/kubeadm.Dockerfile)
#
# Each is the matching systemd base from `make images` with that node's packages already
# installed, so deploying the node is configuration only: the Intranet's nine remaining
# steps take about four seconds and the VNC node's three about two, where installing the
# packages at deploy time took 56 s and 120 s. Nothing stack-specific is baked in — the
# CA, LDAP credentials, mail domain, DNS zones, desktop user and VNC password are all
# still written at deploy (see app/intranet.go and app/vnc.go).
#
# The last two are not node images built from a systemd base. The collector is the
# throwaway container a K3D Diagnostics capture runs pt-k8s-debug-collector in, built
# for DOCKER_PLATFORM like the node images, from percona-toolkit's source (see
# images/k8scollector.Dockerfile).
#
# The kubeadm node image is not baked onto a base either: it is built from ubuntu:24.04 for
# K8S_PLATFORM, which may not be the platform the bases were built for — a Kubernetes node
# has to run natively (see images/kubeadm.Dockerfile). A DOCKER_PLATFORM given on the command
# line sets it too, so one run builds one architecture of everything (see run_k8s_platform).
#
# MClusterAdmin used to be built here too. Upstream now publishes its own image, so
# the node pulls it at deploy (app/mclusteradmin.go) and there is nothing to build.
#
# Usage: service.sh [intranet|vnc|k8scollector|kubeadm|all]  (default: all)
#
# `make images` calls this with `all` once the bases are built; the per-image make targets
# call it with one name. The base pins below must match
# intranetImage() in app/intranet.go and vncImage() in app/vnc.go — those are what a
# deployed node asks Docker for.

set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IMAGES_DIR="$ROOT/images"

# Which base each service image is built from. The Intranet is Oracle Linux 9 whatever
# the canvas says (its bind/squid/roundcube config is written for it), and the VNC
# desktop is Ubuntu 24.04 for the same reason: one image, not one per version the OS
# picker happens to offer.
INTRANET_BASE_OS="oraclelinux"; INTRANET_BASE_VER="9"
VNC_BASE_OS="ubuntu";          VNC_BASE_VER="24.04"


WANT="${1:-all}"
case "$WANT" in
  intranet|vnc|k8scollector|kubeadm|all) ;;
  *) echo "usage: $(basename "$0") [intranet|vnc|k8scollector|kubeadm|all]" >&2; exit 2 ;;
esac

# shellcheck source=platform.sh
. "$IMAGES_DIR/platform.sh"
PLATFORM="$(resolve_platform)" || exit 1
ARCH="${PLATFORM#linux/}"
# Must match k8sCollectorImage() in app/k8sdiag.go.
K8SCOLLECTOR_TAG="dbcanvas-k8scollector:debian-12-${ARCH}-$(image_release "$ROOT")"

# The kubeadm node image: its own platform and tag. Must match kubeadmImage() in app/kubeadm.go.
# K8S_PLATFORM, else a DOCKER_PLATFORM given on the command line, else the Docker host's (see
# run_k8s_platform).
K8S_PLATFORM_RESOLVED="$(run_k8s_platform)" || exit 1
KUBEADM_TAG="dbcanvas-kubeadm:ubuntu-24.04-${K8S_PLATFORM_RESOLVED#linux/}-$(image_release "$ROOT")"

declare -a BUILT=() SKIPPED=() FAILED=()

# build_service <name> <dockerfile> <base_os> <base_version> <tag>
build_service() {
  local name="$1" dockerfile="$2" base_os="$3" base_ver="$4" tag="$5"
  local base="dbcanvas-systemd:${base_os}-${base_ver}-${ARCH}-$(image_release "$ROOT")"

  echo "=================================================================="
  echo "==> building ${tag}  (base=${base}, platform=${PLATFORM})"
  echo "=================================================================="
  # The base is what `make images` builds; without it there is nothing to bake onto.
  if ! docker image inspect "$base" >/dev/null 2>&1; then
    echo "    SKIP  ${tag}  — base image ${base} not found (run 'make images' first)"
    SKIPPED+=("${tag} (no ${base})")
    return
  fi
  # shellcheck disable=SC2046 # flags, one word each
  if docker build $(fresh_flags) \
      --platform "$PLATFORM" \
      --build-arg "BASE_IMAGE=${base}" \
      -f "$IMAGES_DIR/$dockerfile" \
      -t "$tag" \
      "$IMAGES_DIR"; then
    echo "    OK    ${tag}"
    BUILT+=("$tag")
  else
    echo "    FAIL  ${tag}"
    FAILED+=("$tag")
  fi
}

# build_standalone <dockerfile> <tag> <platform> [build-arg ...] — an image with no
# systemd base to bake onto and, in the collector's case, a platform of its own.
build_standalone() {
  local dockerfile="$1" tag="$2" platform="$3"
  shift 3
  local args=()
  for a in "$@"; do args+=(--build-arg "$a"); done
  echo "=================================================================="
  echo "==> building ${tag}  (standalone, platform=${platform})"
  echo "=================================================================="
  # shellcheck disable=SC2046 # flags, one word each
  if docker build $(fresh_flags pull) --platform "$platform" "${args[@]}" -f "$IMAGES_DIR/$dockerfile" -t "$tag" "$IMAGES_DIR"; then
    echo "    OK    ${tag}"
    BUILT+=("$tag")
  else
    echo "    FAIL  ${tag}"
    FAILED+=("$tag")
  fi
}

if [ "$WANT" = "intranet" ] || [ "$WANT" = "all" ]; then
  build_service intranet intranet.Dockerfile "$INTRANET_BASE_OS" "$INTRANET_BASE_VER" \
    "dbcanvas-intranet:${INTRANET_BASE_OS}-${INTRANET_BASE_VER}-${ARCH}-$(image_release "$ROOT")"
fi
if [ "$WANT" = "vnc" ] || [ "$WANT" = "all" ]; then
  build_service vnc vnc.Dockerfile "$VNC_BASE_OS" "$VNC_BASE_VER" \
    "dbcanvas-vnc:${VNC_BASE_OS}-${VNC_BASE_VER}-${ARCH}-$(image_release "$ROOT")"
fi

if [ "$WANT" = "k8scollector" ] || [ "$WANT" = "all" ]; then
  build_standalone k8scollector.Dockerfile "$K8SCOLLECTOR_TAG" "$PLATFORM"
fi

if [ "$WANT" = "kubeadm" ] || [ "$WANT" = "all" ]; then
  build_standalone kubeadm.Dockerfile "$KUBEADM_TAG" "$K8S_PLATFORM_RESOLVED"
fi

echo ""
echo "=================================================================="
echo "Service images: ${#BUILT[@]} built, ${#SKIPPED[@]} skipped, ${#FAILED[@]} failed"
for b in "${BUILT[@]}";   do echo "  OK    $b"; done
for s in "${SKIPPED[@]}"; do echo "  SKIP  $s"; done
for f in "${FAILED[@]}";  do echo "  FAIL  $f"; done
echo "=================================================================="

# A failed service image is a real failure: the node that needs it cannot deploy.
[ "${#FAILED[@]}" -eq 0 ]
