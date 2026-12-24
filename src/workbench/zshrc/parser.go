package zshrc

import (
	"fmt"
	"sort"
	"strings"
)

// Entry represents a parsed element from a zshrc file.
type Entry struct {
	Type    string `json:"type"`  // function | alias | export | path | source | section | other
	Key     string `json:"key"`   // unique identifier
	Value   string `json:"value"` // meaningful content (function body, alias value, etc.)
	Note    string `json:"note"`  // user annotation
	LineNum int    `json:"lineNum"`
}

// ParseContent parses raw zshrc text into structured entries.
// annotations maps entry keys to user-supplied notes.
func ParseContent(content string, annotations map[string]string) []Entry {
	lines := strings.Split(content, "\n")
	var entries []Entry
	for i := 0; i < len(lines); {
		trimmed := strings.TrimSpace(lines[i])
		switch {
		case trimmed == "" || trimmed == "#":
			i++
		case isManagedMarker(trimmed):
			i = skipManagedBlock(lines, i+1)
		default:
			entry, next := parseUserEntry(lines, i, trimmed)
			entry.Note = annotations[entry.Key]
			entries = append(entries, entry)
			i = next
		}
	}
	return entries
}

func isManagedMarker(line string) bool {
	return strings.Contains(line, "Hatch managed block")
}

func skipManagedBlock(lines []string, start int) int {
	for i := start; i < len(lines); i++ {
		if isManagedMarker(lines[i]) {
			return i + 1
		}
	}
	return len(lines)
}

func parseUserEntry(lines []string, i int, trimmed string) (Entry, int) {
	lineNum := i + 1
	if strings.HasPrefix(trimmed, "#") {
		return Entry{Type: "section", Key: fmt.Sprintf("comment:%d", lineNum), Value: strings.TrimSpace(trimmed[1:]), LineNum: lineNum}, i + 1
	}
	if entry, ok := parseAssignment(trimmed, lineNum); ok {
		return entry, i + 1
	}
	for _, prefix := range []string{"source ", ". "} {
		if value, ok := strings.CutPrefix(trimmed, prefix); ok {
			return Entry{Type: "source", Key: fmt.Sprintf("source:%d", lineNum), Value: value, LineNum: lineNum}, i + 1
		}
	}
	if name := detectFuncName(trimmed); name != "" {
		end := functionEnd(lines, i)
		return Entry{Type: "function", Key: name, Value: strings.Join(lines[i:end], "\n"), LineNum: lineNum}, end
	}
	return Entry{Type: "other", Key: fmt.Sprintf("other:%d", lineNum), Value: trimmed, LineNum: lineNum}, i + 1
}

func parseAssignment(line string, lineNum int) (Entry, bool) {
	if value, ok := strings.CutPrefix(line, "PATH="); ok {
		return Entry{Type: "path", Key: "PATH", Value: value, LineNum: lineNum}, true
	}
	for _, kind := range []string{"alias", "export"} {
		rest, ok := strings.CutPrefix(line, kind+" ")
		if !ok {
			continue
		}
		key, value, found := strings.Cut(rest, "=")
		if !found || key == "" {
			break
		}
		key = strings.TrimSpace(key)
		if kind == "alias" {
			value = unquote(value)
		} else if key == "PATH" {
			kind = "path"
		}
		return Entry{Type: kind, Key: key, Value: value, LineNum: lineNum}, true
	}
	return Entry{}, false
}

func functionEnd(lines []string, start int) int {
	depth := 0
	for i := start; i < len(lines); i++ {
		depth += strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
		if depth <= 0 {
			return i + 1
		}
	}
	return len(lines)
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 &&
		((s[0] == '\'' && s[len(s)-1] == '\'') ||
			(s[0] == '"' && s[len(s)-1] == '"')) {
		return s[1 : len(s)-1]
	}
	return s
}

func detectFuncName(line string) string {
	// function name { or function name() {
	if strings.HasPrefix(line, "function ") {
		rest := strings.TrimPrefix(line, "function ")
		parts := strings.Fields(rest)
		if len(parts) > 0 {
			name := strings.TrimSuffix(parts[0], "()")
			name = strings.TrimSuffix(name, "(")
			if isValidFuncName(name) {
				return name
			}
		}
		return ""
	}
	// name() { or name ()
	parenIdx := strings.Index(line, "()")
	if parenIdx > 0 {
		candidate := strings.TrimSpace(line[:parenIdx])
		// Must not contain spaces or shell meta-chars to be a function name.
		if isValidFuncName(candidate) {
			return candidate
		}
	}
	return ""
}

func isValidFuncName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

// Group is a set of entries sharing the same Type.
type Group struct {
	Kind    string   `json:"kind"`    // function / alias / export / path / source / section / other
	Entries []string `json:"entries"` // entry keys
}

// GroupByType buckets entries by Type (sorted by type name) for quick review.
func GroupByType(entries []Entry) []Group {
	buckets := map[string][]string{}
	for _, e := range entries {
		kind := e.Type
		if kind == "" {
			kind = "other"
		}
		buckets[kind] = append(buckets[kind], e.Key)
	}
	kinds := make([]string, 0, len(buckets))
	for k := range buckets {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	out := make([]Group, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, Group{Kind: k, Entries: buckets[k]})
	}
	return out
}
