# Reads a split spec into the caller's variables, so scripts/split-file.sh and
# scripts/prove-split.sh cannot disagree about what a spec says.
#
#   spec_read SPEC
#
# Leaves behind:
#   SPEC_TARGET          the target directory, as written in the spec
#   SPEC_OUTS[i]         output file names, in spec order
#   SPEC_FROMS[i]        first anchor of segment i
#   SPEC_TOS[i]          last anchor of segment i
#   SPEC_IMPORTS[path]   the segment indexes that want this import path, space
#                        separated: one path is often needed by two files
#
# The caller supplies die(). Format: see the header of scripts/split-file.sh.

spec_read() {
	local spec=$1 raw line key rest current=-1 path

	SPEC_TARGET=""
	# Global, because a function's declare is local and the caller is the one
	# that reads these.
	declare -ga SPEC_OUTS=() SPEC_FROMS=() SPEC_TOS=()
	declare -gA SPEC_IMPORTS=()

	while IFS= read -r raw || [ -n "$raw" ]; do
		line=${raw%%#*}
		line=$(printf '%s' "$line" | sed 's/[[:space:]]*$//')
		[ -n "${line//[[:space:]]/}" ] || continue
		read -r key rest <<<"$line"
		rest=${rest:-}
		case "$key" in
		target)
			SPEC_TARGET=${rest%% *}
			[ -n "$SPEC_TARGET" ] || die "$spec: target with no directory"
			;;
		out)
			SPEC_OUTS+=("${rest%% *}")
			SPEC_FROMS+=("")
			SPEC_TOS+=("")
			current=$((${#SPEC_OUTS[@]} - 1))
			;;
		from | to)
			[ "$current" -ge 0 ] || die "$spec: $key before any out"
			rest=${rest%% *}
			[ -n "$rest" ] || die "$spec: $key with no anchor"
			if [ "$key" = from ]; then SPEC_FROMS[$current]=$rest; else SPEC_TOS[$current]=$rest; fi
			;;
		imports)
			[ "$current" -ge 0 ] || die "$spec: imports before any out"
			for path in $rest; do
				SPEC_IMPORTS[$path]="${SPEC_IMPORTS[$path]:-}$current "
			done
			;;
		*)
			die "$spec: line not understood: $raw"
			;;
		esac
	done <"$spec"

	[ "${#SPEC_OUTS[@]}" -gt 0 ] || die "$spec names no output file"
}
