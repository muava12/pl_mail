#!/usr/bin/env bash
# Prove that a split lost nothing: read the original file and the files the
# split produced, and assert four things.
#
#   scripts/prove-split.sh --original FILE --spec SPEC [--dir DIR] [--negative-control]
#
#   1. Every non-blank line of the original outside the package clause and the
#      import block is in the produced files exactly once. Reported as a line
#      multiset diff: lost 0, added 0.
#   2. Every top-level declaration of the original is present in exactly one
#      produced file, byte for byte. A seam that cut a declaration in half
#      breaks this even when the line count still adds up.
#   3. The set of import paths is the same on both sides: nothing dropped,
#      nothing invented.
#   4. Every produced file declares the original's package.
#
# Exit status is 0 only when all four hold.
#
# --negative-control alters a copy of the produced files four ways (a deleted
# line, a duplicated line, a dropped import, a renamed declaration) and checks
# that each alteration is caught. A prover that cannot fail proves nothing, so
# this is the self-test.
#
# WHAT IT DOES NOT PROVE: that each concern landed in the file named after it,
# or that the names read well. A declaration moved between two produced files
# is still present exactly once. That judgement is the spec's and the
# reviewer's job; this script covers loss.
#
# Re-proving a split needs the original, which the split removed:
#
#   git show <commit-before-the-split>:server/cmd/plmail/list_view.go > /tmp/orig.go
#   scripts/prove-split.sh --original /tmp/orig.go --spec scripts/split-specs/list_view.spec

set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
scanner="$here/lib/go-split.awk"
. "$here/lib/split-spec.sh"

die() {
	printf 'prove-split: %s\n' "$*" >&2
	exit 2
}

original=""
spec=""
dir_override=""
negative=0

while [ $# -gt 0 ]; do
	case "$1" in
	--original)
		shift
		original=${1:-}
		;;
	--spec)
		shift
		spec=${1:-}
		;;
	--dir)
		shift
		dir_override=${1:-}
		;;
	--negative-control) negative=1 ;;
	-h | --help)
		sed -n '2,5p' "$0" | grep -v '^#$' | sed 's/^#  *//'
		exit 0
		;;
	*) die "unknown argument: $1" ;;
	esac
	shift
done

[ -n "$original" ] || die "no --original FILE"
[ -n "$spec" ] || die "no --spec SPEC"
[ -f "$original" ] || die "no such original: $original"
[ -f "$spec" ] || die "no such spec: $spec"
[ -f "$scanner" ] || die "missing $scanner"

spec_read "$spec"

dir=${dir_override:-$root/$SPEC_TARGET}
[ -n "$dir" ] || dir=$(dirname "$original")
[ -d "$dir" ] || die "no such directory: $dir"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

package_of() {
	grep -m1 -E '^package[ \t]' "$1" | sed 's/[[:space:]]*$//'
}

imports_of() {
	awk '
		/^import[ \t]*\(/ { inblock = 1; next }
		inblock && /^\)/ { inblock = 0; next }
		inblock && NF { print; next }
		/^import[ \t].*"/ { print }
	' "$1" | sed -n 's/.*"\([^"]*\)".*/\1/p' | sort -u
}

# collect FILE PREFIX [NAME]
#   PREFIX.content   the non-blank lines outside package and imports
#   PREFIX.imports   the import paths, sorted
#   PREFIX.decls     hash, kind, name, span and NAME for every declaration
collect() {
	local file=$1 prefix=$2 name=${3:-} s e kind decl hash
	awk -v mode=content -f "$scanner" "$file" >"$prefix.content"
	imports_of "$file" >"$prefix.imports"
	awk -v mode=decls -f "$scanner" "$file" |
		while IFS=$'\t' read -r s e kind decl; do
			hash=$(sed -n "${s},${e}p" "$file" | sha256sum | cut -d' ' -f1)
			printf '%s\t%s\t%s\t%s-%s\t%s\n' "$hash" "$kind" "$decl" "$s" "$e" "$name"
		done >"$prefix.decls"
}

# compare DIR
# Compares the original against the produced files in DIR. Prints one block and
# returns 1 when any check fails. Leaves the checked file list in $work/files.
compare() {
	local dir=$1 d=$work/run failed=0 file
	rm -rf "$d"
	mkdir -p "$d"

	collect "$original" "$d/orig"
	: >"$d/prod.content"
	: >"$d/prod.imports"
	: >"$d/prod.decls"
	: >"$work/files"
	for file in "${SPEC_OUTS[@]}"; do
		[ -f "$dir/$file" ] || {
			printf '  MISSING %s\n' "$dir/$file"
			failed=1
			continue
		}
		printf '%s\n' "$file" >>"$work/files"
		collect "$dir/$file" "$d/f.$file" "$file"
		cat "$d/f.$file.content" >>"$d/prod.content"
		cat "$d/f.$file.imports" >>"$d/prod.imports"
		cat "$d/f.$file.decls" >>"$d/prod.decls"
	done
	[ "$failed" -eq 0 ] || return 1

	sort "$d/orig.content" >"$d/o.content"
	sort "$d/prod.content" >"$d/p.content"
	sort -u "$d/prod.imports" >"$d/p.imports.sorted"
	sort -u "$d/orig.imports" >"$d/o.imports.sorted"

	# ── per file ─────────────────────────────────────────────────────
	printf '  %-24s %5s %6s %8s\n' FILE LINES DECLS IMPORTS
	while read -r file; do
		printf '  %-24s %5s %6s %8s\n' "$file" \
			"$(wc -l <"$dir/$file")" \
			"$(wc -l <"$d/f.$file.decls")" \
			"$(wc -l <"$d/f.$file.imports")"
	done <"$work/files"

	# ── 1. every line once ───────────────────────────────────────────
	comm -23 "$d/o.content" "$d/p.content" >"$d/lost"
	comm -13 "$d/o.content" "$d/p.content" >"$d/added"
	local n_lost n_added
	n_lost=$(wc -l <"$d/lost")
	n_added=$(wc -l <"$d/added")
	if [ "$n_lost" -eq 0 ] && [ "$n_added" -eq 0 ]; then
		printf '  content lines: %s original, %s produced; lost 0, added 0, each line exactly once\n' \
			"$(wc -l <"$d/o.content")" "$(wc -l <"$d/p.content")"
	else
		printf '  FAIL content lines: lost %s, added %s\n' "$n_lost" "$n_added"
		sed -n '1,5s/^/    lost: /p' "$d/lost"
		sed -n '1,5s/^/    added: /p' "$d/added"
		failed=$((failed + 1))
	fi

	# ── 2. every declaration verbatim, exactly once ──────────────────
	cut -f1 "$d/orig.decls" | sort >"$d/o.declhash"
	cut -f1 "$d/prod.decls" | sort >"$d/p.declhash"
	local n_decl ok=1 line hash
	n_decl=$(wc -l <"$d/o.declhash")
	comm -23 "$d/o.declhash" "$d/p.declhash" >"$d/decl.lost"
	comm -13 "$d/o.declhash" "$d/p.declhash" >"$d/decl.added"
	if [ -s "$d/decl.lost" ] || [ -s "$d/decl.added" ]; then
		ok=0
		while read -r hash; do
			printf '  FAIL declaration altered or missing: %s\n' \
				"$(awk -F'\t' -v h="$hash" '$1 == h { print $2 " " $3 }' "$d/orig.decls" | head -1)"
		done <"$d/decl.lost"
		while read -r hash; do
			printf '  FAIL declaration altered, not in the original verbatim: %s\n' \
				"$(awk -F'\t' -v h="$hash" '$1 == h { print $2 " " $3 }' "$d/prod.decls" | head -1)"
		done <"$d/decl.added"
	fi
	# A declaration that appears twice in the produced side is as wrong as one
	# that appears not at all.
	while read -r line; do
		[ "$line" -gt 1 ] || continue
		ok=0
	done < <(cut -f1 "$d/prod.decls" | sort | uniq -c | awk '$1 > 1 { print $1 }')
	if [ "$ok" -eq 1 ]; then
		printf '  declarations: %s original, all present verbatim exactly once\n' "$n_decl"
	else
		failed=$((failed + 1))
	fi

	# ── 3. the same import paths ─────────────────────────────────────
	comm -23 "$d/o.imports.sorted" "$d/p.imports.sorted" >"$d/imports.lost"
	comm -13 "$d/o.imports.sorted" "$d/p.imports.sorted" >"$d/imports.added"
	if [ -s "$d/imports.lost" ] || [ -s "$d/imports.added" ]; then
		printf '  FAIL import paths differ\n'
		sed -n 's/^/    dropped: /p' "$d/imports.lost"
		sed -n 's/^/    added: /p' "$d/imports.added"
		failed=$((failed + 1))
	else
		printf '  imports: %s paths, set equal\n' "$(wc -l <"$d/o.imports.sorted")"
	fi

	# ── 4. one package ───────────────────────────────────────────────
	local want got bad=0
	want=$(package_of "$original")
	while read -r file; do
		got=$(package_of "$dir/$file")
		[ "$got" = "$want" ] || {
			printf '  FAIL %s declares %s, the original declares %s\n' "$file" "$got" "$want"
			bad=$((bad + 1))
		}
	done <"$work/files"
	if [ "$bad" -eq 0 ]; then
		printf '  package: %s in all %s files\n' "${want#package }" "$(wc -l <"$work/files")"
	else
		failed=$((failed + 1))
	fi

	[ "$failed" -eq 0 ]
}

# ── the proof ────────────────────────────────────────────────────────────
printf 'prove-split: %s\n' "$original"
printf '  original %s lines; produced into %s\n' "$(wc -l <"$original")" "$dir"
if compare "$dir"; then
	printf 'PROVED\n'
	status=0
else
	printf 'FAILED\n'
	status=1
fi

[ "$negative" -eq 1 ] || exit "$status"

# ── the control: a proof that cannot fail proves nothing ─────────────────
# Each mutation breaks one of the four checks, on a copy, and must be caught.
mut=$work/mut
control_failed=0

reset_copy() {
	rm -rf "$mut"
	mkdir -p "$mut"
	local file
	while read -r file; do
		cp "$dir/$file" "$mut/$file"
	done <"$work/files"
}

# A body line, not a brace on its own: deleting it breaks a declaration too,
# which is the point.
pick_body_line() {
	local file=$1 n
	n=$(grep -n $'^	' "$file" | tail -1 | cut -d: -f1)
	[ -n "$n" ] || die "no indented line to alter in $file"
	printf '%s\n' "$n"
}

control() {
	local name=$1 found
	printf 'negative control: %-16s ' "$name"
	if compare "$mut" >"$work/mut.log" 2>&1; then
		printf 'NOT CAUGHT, so the proof cannot see this\n'
		control_failed=1
		return
	fi
	found=$(grep -E '(FAIL|MISSING)' "$work/mut.log" | sed 's/^ *//' | paste -sd';' - | sed 's/;/; /g')
	printf 'caught: %s\n' "$found"
}

largest=$(head -1 "$work/files")
for file in $(cat "$work/files"); do
	[ "$(wc -l <"$dir/$file")" -gt "$(wc -l <"$dir/$largest")" ] && largest=$file
done

reset_copy
n=$(pick_body_line "$mut/$largest")
sed -i "${n}d" "$mut/$largest"
control "deleted line"

reset_copy
n=$(pick_body_line "$mut/$largest")
sed -i "${n}p" "$mut/$largest"
control "duplicated line"

reset_copy
path=$(cat "$work/run/o.imports.sorted" | head -1)
while read -r file; do
	sed -i "\|\"$path\"|d" "$mut/$file"
done <"$work/files"
control "dropped import"

reset_copy
n=$(grep -n '^func [A-Za-z]' "$mut/$largest" | head -1 | cut -d: -f1)
sed -i "${n}s/^func \([A-Za-z0-9_]*\)/func \1Altered/" "$mut/$largest"
control "renamed func"

rm -rf "$mut"
if [ "$control_failed" -ne 0 ]; then
	printf 'prove-split: a mutation was not caught, so the proof means nothing\n' >&2
	exit 1
fi
printf 'prove-split: all four mutations caught\n'
exit "$status"
