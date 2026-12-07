#!/usr/bin/env bash
# Start the Book Hoard e2e stack, seed it and start the hub. TEST ONLY.
# Safe to run again: it changes nothing that is already in place.
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

make_credentials
# Compose needs the hub's tiles file to exist before seed.py fills it.
[[ -s $GEN/services.json ]] || echo '{"title":"Book Hoard e2e","services":[]}' >"$GEN/services.json"
chmod 644 "$GEN/services.json"

echo "up: starting the Services"
compose up -d --wait mariadb grimmory audiobookshelf bookbridge

PYTHONDONTWRITEBYTECODE=1 python3 "$E2E_DIR/seed.py"

echo "up: building and starting the hub behind the sign-on stand-in"
compose up -d --build --wait hub sso

port=${E2E_ADMIN_PORT:-18101}
for _ in $(seq 1 30); do
  [[ $(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/") == 200 ]] && break
  sleep 1
done
[[ $(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/") == 200 ]] ||
  { echo "up: the hub did not answer through the sign-on stand-in" >&2; exit 1; }
compose logs hub 2>&1 | grep 'library-hub started' | tail -1

# What an Admin does next: household libraries marked, new-reader Approved, two Books Shared.
PYTHONDONTWRITEBYTECODE=1 python3 "$E2E_DIR/household.py"

cat <<TXT
up: ready
  Book Hoard as admin-reader (Admin)   http://127.0.0.1:${E2E_ADMIN_PORT:-18101}/
  Book Hoard as reader-one             http://127.0.0.1:${E2E_READER_ONE_PORT:-18102}/
  Book Hoard as reader-two             http://127.0.0.1:${E2E_READER_TWO_PORT:-18103}/
  Book Hoard as young-reader           http://127.0.0.1:${E2E_YOUNG_READER_PORT:-18104}/
  Book Hoard as new-reader             http://127.0.0.1:${E2E_NEW_READER_PORT:-18105}/
  Audiobookshelf                       http://127.0.0.1:${E2E_ABS_PORT:-18378}/
  Grimmory                             http://127.0.0.1:${E2E_GRIMMORY_PORT:-18060}/
  BookBridge                           http://127.0.0.1:${E2E_BRIDGE_PORT:-18081}/
TXT
