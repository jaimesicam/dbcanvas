#!/usr/bin/env bash
# The checks .github/workflows/ci.yml runs, on this machine: web build + off-browser smoke, gofmt, go vet, go test —
# and the browser mount check, which CI does not run (it needs Chrome).
# Usage: scripts/verify.sh            everything (go test can take several minutes)
#        GO_RUN='TestNoStore' scripts/verify.sh   only Go tests matching the pattern
set -euo pipefail
cd "$(dirname "$0")/.."
GO="${GO:-$(command -v go || echo /usr/local/go/bin/go)}"
GOFMT="$(dirname "$GO")/gofmt"

echo "== web: build"; (cd app/web && npm run build --silent)
echo "== web: smoke"; (cd app/web && npm run smoke --silent)
# The same pages mounted in headless Chrome, where effects run (smoke/browser.mjs); it skips,
# without failing, on a machine with no Chrome.
echo "== web: browser smoke"; (cd app/web && npm run smoke:browser --silent)
echo "== gofmt"; out="$("$GOFMT" -l app)"; if [ -n "$out" ]; then echo "not gofmt-formatted:"; echo "$out"; exit 1; fi
echo "== go vet"; (cd app && "$GO" vet ./)
echo "== go test"; (cd app && "$GO" test -count=1 -timeout 20m ${GO_RUN:+-run "$GO_RUN"} ./)
echo "== Cluster Cadet: packs, labs and engine"
(cd app && "$GO" test -count=1 ./internal/clustercadet/)
out="$("$GOFMT" -l clustercadet)"; if [ -n "$out" ]; then echo "not gofmt-formatted:"; echo "$out"; exit 1; fi
(cd clustercadet && "$GO" vet ./... && "$GO" test -count=1 ./...)
echo "verify: OK"
