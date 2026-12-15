# What one Go file is made of, read the same way by scripts/split-file.sh and
# scripts/prove-split.sh.
#
#   awk -v mode=decls       -f scripts/lib/go-split.awk FILE
#   awk -v mode=content     -f scripts/lib/go-split.awk FILE
#   awk -v mode=contentnums -f scripts/lib/go-split.awk FILE
#
# mode=decls, one line per top-level declaration, tab separated fields:
#
#   start line   end line   kind   name
#
# `start` is the first line of the declaration's doc comment, `end` its last
# line, so a comment written above a declaration travels with it. A
# parenthesised const, var or type group is one declaration, named after its
# first member; gofmt gives it one member per line.
#
# mode=content, every non-blank line outside the package clause and the import
# block, one per line, byte for byte. mode=contentnums prints the line number
# of each of those lines instead, which is how a spec's coverage is checked.
#
# WHY ONE SCANNER: a split is proved by deriving the same facts on both sides.
# Two scanners would let a disagreement in the scanner read as a disagreement
# in the split.
#
# WHAT IT ASSUMES, so that a failure is not mistaken for a bug in the tool:
#
#   - the file is gofmt-clean, so every top-level declaration starts at column
#     0 and its kind is followed by a space;
#   - a func's end is found by brace balance alone, which is enough because a Go
#     signature holds no brace;
#   - a raw string (`…`) does not span lines; when one does, the scanner stops
#     tracking quotes and counts the braces inside it.
#
# A brace or a paren inside a comment or a string never counts, which is what
# makes /mail/attachment/{id} in a comment harmless.

BEGIN {
	depth = 0        # braces and parens, for type, const and var
	braces = 0       # braces only, for func
	inblock = 0      # inside a /* … */ comment
	inimport = 0     # inside an import ( … ) group
	lastline = 0
}

# code() is the line with its comments and its strings cut out.
function code(line,   i, n, c, q, out) {
	out = ""
	n = length(line)
	q = ""
	for (i = 1; i <= n; i++) {
		c = substr(line, i, 1)
		if (inblock) {
			if (c == "*" && substr(line, i + 1, 1) == "/") {
				inblock = 0
				i++
			}
			continue
		}
		if (q != "") {
			if (q != "`" && c == "\\") {
				i++
				continue
			}
			if (c == q) q = ""
			continue
		}
		if (c == "/" && substr(line, i + 1, 1) == "/") break
		if (c == "/" && substr(line, i + 1, 1) == "*") {
			inblock = 1
			i++
			continue
		}
		if (c == "\"" || c == "'" || c == "`") {
			q = c
			continue
		}
		out = out c
	}
	return out
}

{
	text[NR] = $0
	stripped[NR] = code($0)
	lastline = NR

	if (mode == "content" || mode == "contentnums") {
		if ($0 ~ /^package[ \t]/) next
		if (inimport) {
			if (stripped[NR] ~ /^\)/) inimport = 0
			next
		}
		if (stripped[NR] ~ /^import[ \t(]/) {
			if (stripped[NR] !~ /\)/) inimport = 1
			next
		}
		if ($0 ~ /^[ \t]*$/) next
		if (mode == "contentnums") print NR
		else print $0
		next
	}

	depthbefore[NR] = depth
	bracebefore[NR] = braces
	for (i = 1; i <= length(stripped[NR]); i++) {
		c = substr(stripped[NR], i, 1)
		if (c == "{" || c == "(") depth++
		else if ((c == "}" || c == ")") && depth > 0) depth--
		if (c == "{") braces++
		else if (c == "}" && braces > 0) braces--
	}
	depthafter[NR] = depth
	braceafter[NR] = braces
}

END {
	if (mode != "decls") exit 0

	for (i = 1; i <= lastline; i++) {
		if (depthbefore[i] != 0 || bracebefore[i] != 0) continue
		if (stripped[i] !~ /^(func|type|const|var)([ \t]|$)/) continue

		kind = stripped[i]
		sub(/[ \t].*$/, "", kind)

		if (kind == "func") {
			# The opening brace closes the declaration, and a wrapped
			# signature may open it several lines below the func word.
			end = i
			for (j = i; j <= lastline; j++) {
				if (braceafter[j] > bracebefore[i]) {
					for (k = j; k <= lastline; k++) {
						if (braceafter[k] == bracebefore[i]) {
							end = k
							break
						}
					}
					break
				}
			}
		} else {
			end = i
			if (depthafter[i] > depthbefore[i]) {
				for (j = i; j <= lastline; j++) {
					if (depthafter[j] == depthbefore[i]) {
						end = j
						break
					}
				}
			}
		}

		start = i
		for (j = i - 1; j >= 1; j--) {
			if (substr(text[j], 1, 2) != "//") break
			start = j
		}

		name = stripped[i]
		sub(/^(func|type|const|var)[ \t]+/, "", name)
		if (substr(name, 1, 1) == "(" && kind == "func") {
			sub(/^\([^)]*\)[ \t]*/, "", name)
		} else if (substr(name, 1, 1) == "(") {
			# A group is named after its first member, which is the name
			# a split spec anchors it by.
			name = ""
			for (k = i + 1; k <= end; k++) {
				c = stripped[k]
				if (c ~ /^[ \t]*[A-Za-z_][A-Za-z0-9_]*/) {
					sub(/^[ \t]*/, "", c)
					sub(/[^A-Za-z0-9_].*$/, "", c)
					name = c
					break
				}
			}
			if (name == "") name = "(group)"
		}
		sub(/[^A-Za-z0-9_].*$/, "", name)

		printf "%d\t%d\t%s\t%s\n", start, end, kind, name
		i = end
	}
}
