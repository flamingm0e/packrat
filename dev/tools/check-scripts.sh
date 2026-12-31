#!/usr/bin/env bash
# Check that the scripts in dev/ parse: nothing else in make ci runs most of
# them, and a quoting error once reached the publishing script. Runs none of
# them, and looks at files git doesn't know yet too. A script sent to a VM
# as text inside another isn't looked into.
#
#   dev/tools/check-scripts.sh [DIR]      (default: dev)
set -euo pipefail
cd "$(dirname "$0")/../.."
DIR=${1:-dev}
bad=0 n=0

while IFS= read -r -d '' f; do
  n=$((n + 1))
  case $f in
    *.sh)
      shell=bash
      [ "$(head -n 1 "$f")" != '#!/bin/sh' ] || shell=sh
      "$shell" -n "$f" || { bad=1; echo "$f doesn't parse" >&2; } ;;
    *.mjs) node --check "$f" || { bad=1; echo "$f doesn't parse" >&2; } ;;
    # compiled in memory: py_compile would leave a __pycache__
    *.py) python3 -c 'import sys; compile(open(sys.argv[1], "rb").read(), sys.argv[1], "exec")' "$f" || { bad=1; echo "$f doesn't parse" >&2; } ;;
  esac
done < <(find "$DIR" -type f \( -name '*.sh' -o -name '*.mjs' -o -name '*.py' \) -print0 | sort -z)

[ "$n" -gt 0 ] || { echo "no scripts in $DIR" >&2; exit 1; }
[ "$bad" = 0 ] || exit 1
echo "scripts: ok ($n parse)"
