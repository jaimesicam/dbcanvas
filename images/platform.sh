#!/usr/bin/env bash
#
# Shared platform resolution for `make images` and `make versions`.
#
# DOCKER_PLATFORM (from the environment, else the Docker host's own architecture) selects the
# single Docker platform a run targets. It must be exactly one of:
#
#   linux/amd64
#   linux/arm64
#
# `make images` builds only that platform, and `make versions` only probes (and records) image
# entries on it, so the host never spends time emulating the other architecture. Left unset it
# is the Docker host's, the same default the app gives nodes (detectPlatforms in
# app/soloservice.go).

# host_platform prints the Docker host's own platform: linux/amd64 or linux/arm64. It asks the
# daemon, since that is what runs the images, and falls back to this machine's when the daemon
# does not answer.
host_platform() {
  local arch
  arch="$(docker info --format '{{.Architecture}}' 2>/dev/null)" || arch=""
  [ -n "$arch" ] || arch="$(uname -m)"
  case "$arch" in
    aarch64|arm64*) printf 'linux/arm64\n' ;;
    x86_64|amd64) printf 'linux/amd64\n' ;;
    *)
      echo "ERROR: unsupported architecture '${arch}': set DOCKER_PLATFORM to linux/amd64 or linux/arm64" >&2
      return 1
      ;;
  esac
}

# check_platform prints $2 when it is one of the two supported platforms, else fails naming $1,
# the variable it came from. Anything else, a comma-separated list included, is a hard error:
# silently ignoring it would build the wrong matrix.
check_platform() {
  local raw
  raw="$(printf '%s' "$2" | sed -E 's/^[[:space:]]*//; s/[[:space:]]*$//')"
  case "$raw" in
    linux/amd64|linux/arm64) printf '%s\n' "$raw" ;;
    *)
      echo "ERROR: $1 must be exactly one of linux/amd64 or linux/arm64 (got '${raw}')" >&2
      return 1
      ;;
  esac
}

# resolve_platform prints the platform a run targets: DOCKER_PLATFORM, else the Docker host's.
resolve_platform() {
  if [ -n "${DOCKER_PLATFORM:-}" ]; then
    check_platform DOCKER_PLATFORM "$DOCKER_PLATFORM"
  else
    host_platform
  fi
}

# home_platform prints the platform this host's own installation runs: the Docker host's,
# whatever DOCKER_PLATFORM says. They differ when a release is built for both architectures from
# one host (`DOCKER_PLATFORM=linux/amd64 make images` on an arm64 Mac), and that build must not
# take over what the installation runs: the plain demo-application tags (images/apps.sh) stay on
# the home platform's images.
home_platform() {
  host_platform
}

# other_platform_entries prints the base-image entries of an images.yaml that are NOT for the
# given platform, exactly as they are. Whatever writes images.yaml — images/build.sh (`make
# images`) and scripts/registry.sh (`make pull-images`) — replaces only its own platform's
# entries and keeps these, so building or pulling one architecture never forgets the other's.
# Prints nothing when the file does not exist.
# $1: images.yaml path, $2: platform whose entries are left out
other_platform_entries() {
  [ -f "$1" ] || return 0
  awk -v keep_not="$2" '
    function flush() { if (blk != "" && plat != keep_not) printf "%s", blk; blk = ""; plat = "" }
    /^  - os:/ { flush(); inblk = 1 }
    /^[^ ]/ { flush(); inblk = 0; next }
    inblk {
      blk = blk $0 "\n"
      if ($1 == "platform:") plat = $2
    }
    END { flush() }
  ' "$1"
}

# versions_file prints the version catalog for a platform: versions.yaml for linux/amd64,
# versions-arm64.yaml for linux/arm64. One file per platform, because what a repository offers
# differs by architecture and a probe on one must never overwrite the other's catalog. Must
# match versionsFilePath() in app/versions.go.
# $1: repo root, $2: platform
versions_file() {
  case "$2" in
    linux/arm64) printf '%s\n' "$1/versions-arm64.yaml" ;;
    *) printf '%s\n' "$1/versions.yaml" ;;
  esac
}

# resolve_k8s_platform prints the platform Kubernetes nodes target: K8S_PLATFORM, else the Docker
# host's. It is separate from DOCKER_PLATFORM because a Kubernetes node has to run natively
# (under emulation its containerd cannot create a pod sandbox). Must match k8sPlatform() and
# detectPlatforms in the app.
resolve_k8s_platform() {
  if [ -n "${K8S_PLATFORM:-}" ]; then
    check_platform K8S_PLATFORM "$K8S_PLATFORM"
  else
    host_platform
  fi
}

# run_k8s_platform prints the platform this run builds, publishes or pulls the Kubeadm node image
# for. A DOCKER_PLATFORM given on the command line (or exported) selects the architecture of the
# whole run, the Kubeadm image included, unless K8S_PLATFORM is given there
# too: that is what makes a release one run per architecture —
#
#   DOCKER_PLATFORM=linux/amd64 make images publish-images
#   DOCKER_PLATFORM=linux/arm64 make images publish-images
#
# — with one of every image in each and no extra build. Without either it is the Docker host's:
# the image this installation's own nodes run.
run_k8s_platform() {
  if [ -z "${K8S_PLATFORM:-}" ] && [ -n "${DOCKER_PLATFORM:-}" ]; then
    resolve_platform
  else
    resolve_k8s_platform
  fi
}

# image_release prints the release every image DBCanvas builds is tagged with: "v" + the repo's
# VERSION file (v0.0.14). It is what lets several installations share one Docker daemon: one
# checkout's `make images` cannot replace the images another, on a different release, deploys
# from — and installations on the same release share them instead of each building their own.
# Must match imageRelease() in app/instance.go, which reads the same VERSION (stamped into the app).
# $1: repo root
image_release() {
  local v
  v="$(tr -d '[:space:]' <"$1/VERSION" 2>/dev/null)"
  printf 'v%s\n' "${v:-dev}"
}

# fresh_flags prints the docker build flags of a build that takes nothing old: with FRESH=1, no
# build cache, so every package is installed again at its newest version, and (with "pull") the
# newest image of each FROM. A release is built this way, for the security updates its bases and
# packages had since the last one. The images baked on a dbcanvas-systemd base leave "pull" out:
# that base exists only on this host.
# $1: pull, or nothing
fresh_flags() {
  [ "${FRESH:-}" = 1 ] || return 0
  if [ "${1:-}" = pull ]; then printf -- '--pull --no-cache\n'; else printf -- '--no-cache\n'; fi
}
