#!/usr/bin/env bash
# Take the e2e screenshots in Chromium and WebKit. TEST ONLY.
#
# The browsers run inside the pinned Playwright image, which carries the system
# libraries WebKit needs, so nothing is installed on the host. The container
# uses the host network only to reach the stack's loopback ports.
# BROWSERS, READERS and the E2E_*_PORT overrides are passed through to shots.js.
set -euo pipefail
E2E_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

# Keep the playwright-core version equal to the image's.
PLAYWRIGHT_VERSION=1.55.1
IMAGE="mcr.microsoft.com/playwright:v${PLAYWRIGHT_VERSION}-noble@sha256:2f29369043d81d6d69a815ceb80760f55e85f5020371ad06a4d996f18503ad1c"

mkdir -p "$E2E_DIR/out"
pass=()
for name in BROWSERS READERS E2E_ADMIN_PORT E2E_READER_ONE_PORT E2E_READER_TWO_PORT E2E_YOUNG_READER_PORT; do
  [[ -n ${!name:-} ]] && pass+=(-e "$name=${!name}")
done

exec docker run --rm --network host --ipc host --user "$(id -u):$(id -g)" \
  -e HOME=/tmp -e OUT=/out -e npm_config_update_notifier=false "${pass[@]}" \
  -v "$E2E_DIR/shots.js:/e2e/shots.js:ro" -v "$E2E_DIR/out:/out" \
  "$IMAGE" sh -ec "
    cd /tmp
    npm install --silent --no-save --no-audit --no-fund playwright-core@${PLAYWRIGHT_VERSION}
    PLAYWRIGHT=/tmp/node_modules/playwright-core node /e2e/shots.js"
