#!/usr/bin/env bash
# Split one Go file into several, copying line ranges verbatim.
#
#   scripts/split-file.sh SOURCE SPEC [--check]
#
# SOURCE is the file to split. SPEC is a file that names the output files and
# the ranges they get. The spec is committed beside the split, so a reviewer
# can re-run it and scripts/prove-split.sh can prove the result.
#
# WHY THIS EXISTS: a split done by hand is five copy-pastes and one edited
# line, and nothing afterwards can say whether a line was retyped instead of
# moved. Here every produced line comes out of the source with sed, so the
# proof is about the ranges, not about typing.
#
# THE SPEC
# ────────
#   target DIR      directory the produced files go in, repo-relative. Defaults
#                   to the directory of SOURCE.
#
#   out NAME.go     starts a segment, written to DIR/NAME.go
#   from ANCHOR     first line of the segment
#   to ANCHOR       last line of the segment
#   imports PATH …  import paths the segment needs; repeatable. Each path must
#                   be imported by SOURCE, and its import line is copied
#                   verbatim from SOURCE, alias and all.
#
# ANCHOR is the name of a top-level declaration, and the range then takes the
# whole declaration with the comment written above it. A parenthesised const,
# var or type group is anchored by its first member. ANCHOR may also be
# line:N, for a comment block that stands on its own and belongs to no
# declaration.
#
# THE SEGMENTS MUST TILE: every non-blank line of SOURCE outside the package
# clause and the import block falls in exactly one range. A gap, an overlap or
# a segment out of order stops the run and is reported with line numbers.
#
# A produced file is the package clause, an import block, and the copied lines,
# nothing else. It is not formatted afterwards: the source is gofmt-clean, so
# its lines already are, and adding nothing keeps the proof honest, since
# prove-split.sh reports one added line as a failure.

set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
scanner="$here/lib/go-split.awk"

die() {
	printf 'split-file: %s\n' "$*" >&2
	exit 1
}

source_file=""
spec_file=""
check_only=0

while [ $# -gt 0 ]; do
	case "$1" in
	--check) check_only=1 ;;
	-h | --help)
		sed -n '2,5p' "$0" | grep -v '^#$' | sed 's/^#  *//'
		exit 0
		;;
	-*) die "unknown option $1" ;;
	*)
		if [ -z "$source_file" ]; then
			source_file=$1
		elif [ -z "$spec_file" ]; then
			spec_file=$1
		else
			die "takes one source and one spec; got a third argument: $1"
		fi
		;;
	esac
	shift
done

[ -n "$source_file" ] && [ -n "$spec_file" ] ||
	die "usage: $0 SOURCE SPEC [--check]"
[ -f "$source_file" ] || die "no such source: $source_file"
[ -f "$spec_file" ] || die "no such spec: $spec_file"
[ -f "$scanner" ] || die "missing $scanner"

lines=$(wc -l <"$source_file")
[ "$lines" -gt 0 ] || die "$source_file is empty"
[ -z "$(tail -c 1 "$source_file")" ] || die "$source_file does not end with a newline"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# A segment may be written over the source itself, so everything below reads a
# snapshot taken now and never the file being replaced.
snapshot=$work/source
cp "$source_file" "$snapshot"

# ── the source, read once ────────────────────────────────────────────────
awk -v mode=decls -f "$scanner" "$snapshot" >"$work/decls"
awk -v mode=contentnums -f "$scanner" "$snapshot" >"$work/content"

package_line=$(grep -m1 -E '^package[ \t]' "$snapshot") ||
	die "$source_file has no package clause"

# The import block as copied lines. The whole line is kept, never rebuilt from
# the path, so an alias cannot be lost.
# Blank lines are kept: they separate the standard library from the module's own
# packages, and gofmt sorts inside a group without merging groups.
awk '
	/^import[ \t]*\(/ { inblock = 1; next }
	inblock && /^\)/ { inblock = 0; next }
	inblock { print; next }
	/^import[ \t].*"/ { print }
' "$snapshot" >"$work/imports"

declare -A decl_start=() decl_end=()
while IFS=$'\t' read -r start end _kind name; do
	[ -n "$name" ] || continue
	[ -z "${decl_start[$name]:-}" ] || die "two declarations named $name in $source_file"
	decl_start[$name]=$start
	decl_end[$name]=$end
done <"$work/decls"

# ── the spec ─────────────────────────────────────────────────────────────
. "$here/lib/split-spec.sh"
spec_read "$spec_file"

target=$(dirname "$source_file")
if [ -n "$SPEC_TARGET" ]; then
	[ -d "$root/$SPEC_TARGET" ] || die "target directory does not exist: $SPEC_TARGET"
	target=$root/$SPEC_TARGET
fi
outs=("${SPEC_OUTS[@]}")
froms=("${SPEC_FROMS[@]}")
tos=("${SPEC_TOS[@]}")
declare -A wanted=()
for path in "${!SPEC_IMPORTS[@]}"; do wanted[$path]=${SPEC_IMPORTS[$path]}; done

anchor_line() {
	local anchor=$1 side=$2 what=$3
	if [ "${anchor#line:}" != "$anchor" ]; then
		local n=${anchor#line:}
		case "$n" in '' | *[!0-9]*) die "$what $side: not a line number: $anchor" ;; esac
		[ "$n" -ge 1 ] && [ "$n" -le "$lines" ] ||
			die "$what $side: line $n is outside $source_file"
		printf '%s\n' "$n"
		return
	fi
	if [ -z "${decl_start[$anchor]:-}" ]; then
		printf 'split-file: %s %s: %s is not a declaration in %s. It declares:\n' \
			"$what" "$side" "$anchor" "$source_file" >&2
		cut -f4 "$work/decls" | paste -sd' ' - >&2
		exit 1
	fi
	if [ "$side" = to ]; then
		printf '%s\n' "${decl_end[$anchor]}"
	else
		printf '%s\n' "${decl_start[$anchor]}"
	fi
}

# ── resolve and check the ranges ─────────────────────────────────────────
declare -A segment_of=()
starts=()
ends=()
for i in "${!outs[@]}"; do
	[ -n "${froms[$i]}" ] || die "out ${outs[$i]} has no from"
	[ -n "${tos[$i]}" ] || die "out ${outs[$i]} has no to"
	s=$(anchor_line "${froms[$i]}" from "out ${outs[$i]}")
	e=$(anchor_line "${tos[$i]}" to "out ${outs[$i]}")
	[ "$s" -le "$e" ] ||
		die "out ${outs[$i]}: from ${froms[$i]} (line $s) is after to ${tos[$i]} (line $e)"
	if [ "$i" -gt 0 ] && [ "$s" -le "${ends[$((i - 1))]}" ]; then
		die "${outs[$i]} starts at line $s, at or before ${outs[$((i - 1))]} ending at ${ends[$((i - 1))]}; write the segments in file order"
	fi
	starts[$i]=$s
	ends[$i]=$e
	for ((n = s; n <= e; n++)); do
		[ -z "${segment_of[$n]:-}" ] ||
			die "line $n is in both ${outs[${segment_of[$n]}]} and ${outs[$i]}"
		segment_of[$n]=$i
	done
done

gaps=0
while read -r n; do
	[ -n "${segment_of[$n]:-}" ] && continue
	if [ "$gaps" -lt 5 ]; then
		printf 'split-file: line %s of %s is in no segment: %s\n' \
			"$n" "$source_file" "$(sed -n "${n}p" "$snapshot")" >&2
	fi
	gaps=$((gaps + 1))
done < <(cut -f1 "$work/content")
if [ "$gaps" -gt 0 ]; then
	die "$gaps non-blank line(s) of $source_file are in no segment; anchor the block with line:N"
fi

# ── the import lines, copied out of the source ───────────────────────────
declare -A import_line=()
while IFS= read -r line; do
	path=${line#*\"}
	path=${path%%\"*}
	if [ -n "$path" ] && [ -z "${import_line[$path]:-}" ]; then
		import_line[$path]=$line
	fi
done <"$work/imports"

for path in "${!wanted[@]}"; do
	if [ -z "${import_line[$path]:-}" ]; then
		printf 'split-file: %s is not imported by %s. It imports:\n' "$path" "$source_file" >&2
		for p in "${!import_line[@]}"; do printf '  %s\n' "$p" >&2; done
		exit 1
	fi
done

# emit_imports SEGMENT
# The import lines that segment needs, in source order, with the blank line
# that separated the standard library from the module's own packages kept when
# both sides survive.
emit_imports() {
	local i=$1 line path group=0 any=0
	while IFS= read -r line; do
		if [ -z "$line" ]; then
			group=1
			continue
		fi
		path=${line#*\"}
		path=${path%%\"*}
		case " ${wanted[$path]:-} " in
		*" $i "*)
			if [ "$group" -eq 1 ] && [ "$any" -eq 1 ]; then
				printf '\n'
				group=0
			fi
			printf '%s\n' "$line"
			any=1
			;;
		esac
	done <"$work/imports"
}

# ── write ────────────────────────────────────────────────────────────────
printf 'split-file: %s, %s lines\n' "$source_file" "$lines"
for i in "${!outs[@]}"; do
	printf '  %-24s lines %s..%s  %s lines\n' "${outs[$i]}" "${starts[$i]}" \
		"${ends[$i]}" "$((ends[i] - starts[i] + 1))"
done

if [ "$check_only" -eq 1 ]; then
	printf 'split-file: --check, nothing written\n'
	exit 0
fi

for i in "${!outs[@]}"; do
	out=$target/${outs[$i]}
	tmp=$work/out.$i
	# The import lines this segment needs, in the source's own order and its own
	# grouping, so the block reads like the file it came from.
	emit_imports "$i" >"$work/imports.$i"
	{
		printf '%s\n' "$package_line"
		if [ -s "$work/imports.$i" ]; then
			printf '\nimport (\n'
			cat "$work/imports.$i"
			printf ')\n\n'
		else
			# No imports: gofmt keeps no blank line between the package
			# clause and what follows it.
			printf '\n'
		fi
		sed -n "${starts[i]},${ends[i]}p" "$snapshot"
	} >"$tmp"
	mv "$tmp" "$out"
	printf '  wrote %s\n' "$out"
done

# A produced file that gofmt would change means a seam landed inside a
# declaration, and gofmt would then be editing the copy.
if command -v gofmt >/dev/null; then
	for i in "${!outs[@]}"; do
		gofmt -l "$target/${outs[$i]}" || true
	done >"$work/unformatted"
	if [ -s "$work/unformatted" ]; then
		printf 'split-file: gofmt would change these, so a seam is wrong:\n' >&2
		cat "$work/unformatted" >&2
		exit 1
	fi
fi

printf 'split-file: done. Prove it with scripts/prove-split.sh.\n'
