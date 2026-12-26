#!/usr/bin/env bash
# Look for personal and internal names in what Packrat publishes: the
# tracked files, and the programs and the site if they're built (#404).
#
# The patterns are in .private-words at the top of the repository (one
# extended regular expression a line, any case; # starts a comment). It's
# git-ignored: a list of private names must not be published either.
# Without it there's nothing to look for, and the check says so.
set -euo pipefail
cd "$(dirname "$0")/../.."
W=.private-words
[ -f $W ] || { echo "privacy check: skipped, no $W here"; exit 0; }
words=$(command grep -vE '^[[:space:]]*(#|$)' $W | paste -sd'|')
[ -n "$words" ] || { echo "privacy check: $W has no patterns" >&2; exit 1; }
# the project's own working papers, which aren't published
private=(':!blueprint' ':!AGENTS.md' ':!CLAUDE.md' ':!.claude' ':!dev/private.mk' ':!dev/export')
export LC_ALL=C
found=0
# hits CMD…: run a grep; 0 = something found, 1 = nothing, more = it failed.
hits() {
	local rc=0
	"$@" || rc=$?
	case $rc in 0) found=1 ;; 1) ;; *) echo "privacy check: couldn't look ($rc)" >&2; exit 1 ;; esac
}
hits git grep --untracked -InEi "$words" -- "${private[@]}"
# not images and fonts: their bytes spell short names by chance, so look at
# new screenshots yourself
for f in site/build bin/packratd bin/pkr; do
	[ ! -e $f ] || hits command grep -raoEi --exclude='*.png' --exclude='*.ico' --exclude='*.woff2' "$words" $f
done
[ $found = 0 ] || { echo "privacy check: the names above must not be published" >&2; exit 1; }
echo "privacy check: ok"
