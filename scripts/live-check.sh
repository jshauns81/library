#!/usr/bin/env bash
# Reads a running hub's log on standard input and says whether the hub is
# healthy. It reads the last "library-hub started" line and the last "health"
# line, which the hub writes after each pass over its covers.
#
#   docker logs library-hub 2>&1 | scripts/live-check.sh [expected-version]
#
# Exit 0: healthy. Exit 1: a fault, named on standard output. Exit 2: the hub
# has not reported yet (it reports within a few minutes of starting), or it
# holds no Books to check.
set -euo pipefail

expected="${1:-}"
log="$(cat)"
started="$(grep -E 'library-hub started version=' <<<"$log" | tail -n 1 || true)"
# Only a health line written since the last start counts.
health="$(awk '/library-hub started version=/{h=""} / health version=/{h=$0} END{print h}' <<<"$log")"

field() { sed -n "s/.* $1=\"\{0,1\}\([^\" ]*\)\"\{0,1\}.*/\1/p" <<<"$2"; }

if [[ -z "$started" ]]; then
  echo "FAIL: the log has no start line, so the hub did not start or the log is cut short"
  exit 1
fi
version="$(field version "$started")"
faults=()
[[ -n "$expected" && "$version" != "$expected" ]] && faults+=("the hub runs version $version, not $expected")

if [[ -z "$health" ]]; then
  if ((${#faults[@]})); then printf 'FAIL: %s\n' "${faults[@]}"; exit 1; fi
  echo "WAIT: hub $version has started and has not reported on itself yet"
  exit 2
fi

wanted="$(field covers_wanted "$health")"; kept="$(field covers_kept "$health")"
none="$(field covers_none "$health")"; later="$(field covers_later "$health")"
reasons="$(field reasons "$health")"; stale="$(field stale "$health")"

((later > 0)) && faults+=("$later of $wanted covers could not be fetched ($reasons)")
[[ -n "$stale" ]] && faults+=("not answering: $stale")
# A household's Books nearly all have a cover somewhere. Fewer than three in
# four kept means a source is refusing covers rather than lacking them.
((wanted > 0 && kept * 4 < wanted * 3)) && faults+=("only $kept of $wanted Books have a cover ($none have none anywhere)")

if ((${#faults[@]})); then
  printf 'FAIL: %s\n' "${faults[@]}"
  exit 1
fi
if ((wanted == 0)); then
  echo "NOTHING CHECKED: hub $version holds no matched Books, so no cover was looked for"
  exit 2
fi
echo "OK: hub $version, $kept of $wanted Books have a cover, $none have none anywhere, every source answering"
