#!/usr/bin/env bash
# Stop the Book Hoard e2e stack. TEST ONLY.
#   ./down.sh            stop the containers, keep the volumes and credentials
#   ./down.sh --volumes  also delete the volumes, the generated credentials,
#                        the hub's environment and the synthetic Books
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

make_credentials   # compose needs the variables to read the file, even to stop
if [[ ${1:-} == --volumes ]]; then
  compose down --volumes --remove-orphans
  rm -rf "$GEN"
  echo "down: removed the containers, volumes and everything under e2e/.generated"
else
  compose down --remove-orphans
  echo "down: stopped. Volumes kept; ./down.sh --volumes deletes them."
fi
