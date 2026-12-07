package settings

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// maxSuggestDistance is the largest edit distance at which a known key is
// offered as the likely intended one.
const maxSuggestDistance = 2

// unknownKeyError returns an error for the first key in md that the decoder
// didn't read, or nil if it read them all. known returns the keys the file
// may define at an unknown key's path. The error gives the key's line and,
// if a known key is close, that key's name. It never quotes the unknown
// key, because a person can paste a secret as a bare TOML key, and the
// error reaches the journal, the log, and catalog status.
func unknownKeyError(file string, data []byte, md toml.MetaData, known func(toml.Key) map[string]bool) error {
	undecoded := md.Undecoded()
	if len(undecoded) == 0 {
		return nil
	}
	path := undecoded[0]
	name := path[len(path)-1]
	msg := "unknown key"
	if line := keyLine(data, name); line > 0 {
		msg = fmt.Sprintf("line %d: %s", line, msg)
	}
	if suggestion := nearestKey(name, known(path)); suggestion != "" {
		msg += "; did you mean " + suggestion + "?"
	}
	return fmt.Errorf("parse %s: %s", file, msg)
}

// inlineKey matches name, bare or quoted, right after a { or a comma and
// before an =, which is how a key sits in an inline table that shares its
// line with other keys.
func inlineKey(name string) *regexp.Regexp {
	return regexp.MustCompile(`[{,]\s*` + keyPattern(name) + `\s*=`)
}

// tableKey matches name, bare or quoted, given a table as its value, right
// after a { or a comma, and also at the start of a line if atStart.
func tableKey(name string, atStart bool) *regexp.Regexp {
	before := `[{,]`
	if atStart {
		before = `(?:^|[{,])`
	}
	return regexp.MustCompile(before + `\s*` + keyPattern(name) + `\s*=\s*\{`)
}

// keyPattern matches name as a bare, double-quoted, or single-quoted key.
func keyPattern(name string) string {
	n := regexp.QuoteMeta(name)
	return `(?:` + n + `|"` + n + `"|'` + n + `')`
}

// keyLine returns the number of the first line of data that defines a key or
// table whose last part is name, or 0 if there is none. Comment lines don't
// count, and a key inside an inline table counts as its line's.
func keyLine(data []byte, name string) int {
	inline := inlineKey(name)
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if leadingKey(line) == name || matchesInCode(inline, line) {
			return i + 1
		}
	}
	return 0
}

// tableLine returns the number of the first line of data, counting from
// line from, that gives name a table: a table header whose last part is
// name, or name = { at the start of the line or in an inline table. Line
// from defines watch itself, so its own header or key never counts, only a
// table inside an inline table on it. tableLine returns 0 if there is none.
func tableLine(data []byte, name string, from int) int {
	anywhere, inline := tableKey(name, true), tableKey(name, false)
	lines := strings.Split(string(data), "\n")
	for i := max(from-1, 0); i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if i == from-1 {
			if matchesInCode(inline, line) {
				return i + 1
			}
			continue
		}
		if (strings.HasPrefix(line, "[") && leadingKey(line) == name) || matchesInCode(anywhere, line) {
			return i + 1
		}
	}
	return 0
}

// leadingKey returns the last part of the table a header line opens, or of
// the key before the first = on any other line, unquoted. It returns "" for
// a comment line or a line with no =. line must be trimmed.
func leadingKey(line string) string {
	var key string
	switch {
	case strings.HasPrefix(line, "#"):
		return ""
	case strings.HasPrefix(line, "["):
		key, _, _ = strings.Cut(line, "]")
		key = strings.TrimLeft(key, "[")
	default:
		var found bool
		key, _, found = strings.Cut(line, "=")
		if !found {
			return ""
		}
	}
	parts := strings.Split(key, ".")
	return strings.Trim(strings.TrimSpace(parts[len(parts)-1]), `"'`)
}

// matchesInCode reports whether re matches line at a place outside every
// quoted string and comment.
func matchesInCode(re *regexp.Regexp, line string) bool {
	hidden := quotedOrComment(line)
	for _, loc := range re.FindAllStringIndex(line, -1) {
		if !hidden[loc[0]] {
			return true
		}
	}
	return false
}

// quotedOrComment marks each byte of line that comes after a string's
// opening quote, up to and including its closing quote, or in a comment. A
// basic string ("...") ends at the first quote no backslash escapes; a
// literal string ('...') has no escapes. A string that spans lines isn't
// followed onto the next line.
func quotedOrComment(line string) []bool {
	hidden := make([]bool, len(line))
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote == 0 {
			if c == '#' {
				for j := i; j < len(line); j++ {
					hidden[j] = true
				}
				return hidden
			}
			if c == '"' || c == '\'' {
				quote = c
			}
			continue
		}
		hidden[i] = true
		if escaped {
			escaped = false
			continue
		}
		if c == quote {
			quote = 0
			continue
		}
		escaped = quote == '"' && c == '\\'
	}
	return hidden
}

// nearestKey returns the key in known closest to name, or "" if none is
// within maxSuggestDistance. Among equally close keys it returns the first
// in alphabetical order, so the message doesn't vary between runs.
func nearestKey(name string, known map[string]bool) string {
	keys := make([]string, 0, len(known))
	for k := range known {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	best, bestDistance := "", maxSuggestDistance+1
	for _, k := range keys {
		if d := levenshtein(name, k); d < bestDistance {
			best, bestDistance = k, d
		}
	}
	return best
}

// levenshtein returns the number of single-character edits that turn a into b.
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
