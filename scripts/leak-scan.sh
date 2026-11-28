#!/usr/bin/env bash
# Generic leak scan over tracked files. Needs only bash, git and grep.
# Reports file:line and the rule name; never prints the matched text.
# Exit 0 when clean, 1 on findings, 2 on usage errors.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

SELF="scripts/leak-scan.sh"

# The one documented placeholder subnet, allowed only inside .env.example.
ALLOW_FILE=".env.example"
ALLOW_RE='172\.31\.250\.[0-9]{1,3}(/[0-9]{1,2})?'

OCTET='[0-9]{1,3}'
NOT_IP_L='(^|[^0-9.])'
NOT_IP_R='($|[^0-9])'

# rule name | extended regex
RULES=(
  "private-key|-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----"
  "github-token|gh[pousr]_[A-Za-z0-9]{30,}"
  "github-pat|github_pat_[A-Za-z0-9_]{20,}"
  "api-key-sk|(^|[^A-Za-z0-9])sk-[A-Za-z0-9_-]{20,}"
  "home-path-linux|/home/[A-Za-z0-9._-]+/"
  "home-path-macos|/Users/[A-Za-z0-9._-]+/"
  "tailnet-hostname|\\.ts\\.net([^A-Za-z0-9]|$)"
  "rfc1918-10|${NOT_IP_L}10\\.${OCTET}\\.${OCTET}\\.${OCTET}${NOT_IP_R}"
  "rfc1918-192-168|${NOT_IP_L}192\\.168\\.${OCTET}\\.${OCTET}${NOT_IP_R}"
  "rfc1918-172-16-31|${NOT_IP_L}172\\.(1[6-9]|2[0-9]|3[01])\\.${OCTET}\\.${OCTET}${NOT_IP_R}"
)

findings=0

for entry in "${RULES[@]}"; do
  rule=${entry%%|*}
  re=${entry#*|}
  # -I skips binary files; output is "file:line:text" and the text is dropped below.
  while IFS= read -r hit; do
    file=${hit%%:*}
    rest=${hit#*:}
    line=${rest%%:*}
    text=${rest#*:}
    if [[ $file == "$ALLOW_FILE" ]]; then
      stripped=$(printf '%s' "$text" | sed -E "s#${ALLOW_RE}##g")
      if ! printf '%s' "$stripped" | grep -qE -e "$re"; then
        continue
      fi
    fi
    printf '%s:%s: %s\n' "$file" "$line" "$rule"
    findings=$((findings + 1))
  done < <(git grep -nIE -e "$re" -- . ":(exclude)$SELF" || true)
done

if ((findings > 0)); then
  echo "leak-scan: ${findings} finding(s)" >&2
  exit 1
fi
echo "leak-scan: clean"
