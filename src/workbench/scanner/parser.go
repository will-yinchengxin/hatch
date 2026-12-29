package scanner

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"hatch/core/config"
)

const (
	commentLines    = 20
	annotationLines = 50
	serviceLines    = 200
)

// readMetadata shares the first 50 lines between annotations, description
// and service detection. Schedule-only lookups never need the latter two.
func readMetadata(path string, annotationsOnly bool) (config.ScriptMeta, bool) {
	meta, found, _ := readScript(path, annotationsOnly, false)
	return meta, found
}

func readScript(path string, annotationsOnly, requireShebang bool) (config.ScriptMeta, bool, bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return config.ScriptMeta{Language: languageFromHeader(path, "")}, false, !requireShebang
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	if requireShebang {
		prefix, _ := reader.Peek(2)
		if string(prefix) != "#!" {
			return config.ScriptMeta{}, false, false
		}
	}
	sc := bufio.NewScanner(reader)
	var header [annotationLines]string
	n := 0
	for n < len(header) && sc.Scan() {
		header[n] = sc.Text()
		n++
	}
	meta, found := parseAnnotations(header[:n])
	if annotationsOnly {
		return meta, found, true
	}
	if meta.Desc == "" {
		meta.Desc = headerComment(header[:min(n, commentLines)])
	}
	if !found {
		if service, cmds := detectServicePattern(header[:n], sc); service {
			meta.Type, meta.Commands = config.TypeService, cmds
		}
	}
	meta.Language = languageFromHeader(path, header[0])
	return meta, found, true
}

func parseHatchAnnotations(path string) (config.ScriptMeta, bool) {
	return readMetadata(path, true)
}

func parseAnnotations(lines []string) (config.ScriptMeta, bool) {
	var meta config.ScriptMeta
	found := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)

		// Strip comment prefixes: #, //, --
		for _, prefix := range []string{"#", "//", "--"} {
			if strings.HasPrefix(line, prefix) {
				line = strings.TrimSpace(line[len(prefix):])
				break
			}
		}

		if !strings.HasPrefix(line, "@hatch.") {
			continue
		}
		found = true

		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		// Strip inline comments after value
		if idx := strings.Index(val, "#"); idx > 0 {
			val = strings.TrimSpace(val[:idx])
		}

		switch key {
		case "@hatch.name":
			meta.Name = val
		case "@hatch.desc":
			meta.Desc = val
		case "@hatch.type":
			switch val {
			case "service":
				meta.Type = config.TypeService
			default:
				meta.Type = config.TypeOneshot
			}
		case "@hatch.commands":
			for _, cmd := range strings.Split(val, ",") {
				if c := strings.TrimSpace(cmd); c != "" {
					meta.Commands = append(meta.Commands, c)
				}
			}
		case "@hatch.pidfile":
			meta.PidFile = val
		case "@hatch.tags":
			for _, tag := range strings.Split(val, ",") {
				if t := strings.TrimSpace(tag); t != "" {
					meta.Tags = append(meta.Tags, t)
				}
			}
		case "@hatch.schedule":
			meta.Schedule = val
		case "@hatch.requires":
			for _, r := range strings.Split(val, ",") {
				if c := strings.TrimSpace(r); c != "" {
					meta.Requires = append(meta.Requires, c)
				}
			}
		case "@hatch.health":
			meta.HealthURL = val
		case "@hatch.arg":
			if arg, ok := parseArgAnnotation(val); ok {
				meta.Args = append(meta.Args, arg)
			}
		case "@hatch.preset":
			name, args, _ := strings.Cut(val, "|")
			name, args = strings.TrimSpace(name), strings.TrimSpace(args)
			if name != "" || args != "" {
				if name == "" {
					name = args
				}
				meta.Presets = append(meta.Presets, config.CommandPreset{Name: name, Args: args})
			}
		}
	}

	return meta, found
}

// parseArgAnnotation parses "@hatch.arg: name | --flag | default | required".
// Only name is mandatory; flag empty means a positional argument. Default is
// shown as a hint only: the UI omits empty args so the script applies it.
func parseArgAnnotation(val string) (config.ArgDef, bool) {
	parts := strings.Split(val, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if parts[0] == "" {
		return config.ArgDef{}, false
	}
	arg := config.ArgDef{Name: parts[0]}
	if len(parts) > 1 {
		arg.Flag = parts[1]
	}
	if len(parts) > 2 {
		arg.Default = parts[2]
	}
	if len(parts) > 3 {
		arg.Required = strings.EqualFold(parts[3], "required")
	}
	return arg, true
}

// detectServicePattern scans the first 200 lines for start/stop/restart/reload
// patterns common in init-style and daemon control scripts (shell & python).
// Returns (true, commands) when at least start+stop are found.
func detectServicePattern(header []string, rest *bufio.Scanner) (bool, []string) {
	var sb strings.Builder
	for _, line := range header {
		sb.WriteString(strings.ToLower(line))
		sb.WriteByte('\n')
	}
	for n := annotationLines; len(header) == annotationLines && n < serviceLines && rest.Scan(); n++ {
		sb.WriteString(strings.ToLower(rest.Text()))
		sb.WriteByte('\n')
	}
	text := sb.String()

	known := []string{"start", "stop", "restart", "reload", "status"}
	var found []string
	for _, cmd := range known {
		if matchesServiceCmd(text, cmd) {
			found = append(found, cmd)
		}
	}

	if containsStr(found, "start") && containsStr(found, "stop") {
		return true, found
	}
	return false, nil
}

// matchesServiceCmd returns true when cmd appears as a standalone service verb
// in text (case statement arm, quoted comparison, usage hint, etc.).
func matchesServiceCmd(text, cmd string) bool {
	for _, pattern := range []string{
		cmd + ")",       // case arm:   start)
		`"` + cmd + `"`, // quoted:     "start"
		`'` + cmd + `'`, // quoted:     'start'
		"|" + cmd + "|", // usage hint: {start|stop}
		"|" + cmd + "}",
		"{" + cmd + "|",
	} {
		if strings.Contains(text, pattern) {
			return true
		}
	}
	return false
}

func containsStr(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// headerComment returns the first descriptive comment near the top of a
// script (after the shebang, skipping @hatch lines, separators and encoding
// pragmas), or a one-line Python docstring. Stops at the first code line.
func headerComment(lines []string) string {
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#!") {
			continue
		}
		text, isComment := "", false
		for _, prefix := range []string{"#", "//", "--"} {
			if strings.HasPrefix(line, prefix) {
				text, isComment = strings.TrimSpace(strings.TrimLeft(line, prefix)), true
				break
			}
		}
		if !isComment {
			for _, q := range []string{`"""`, "'''"} {
				if strings.HasPrefix(line, q) {
					text, isComment = strings.TrimSpace(strings.Trim(line, q)), true
				}
			}
		}
		if !isComment {
			return ""
		}
		lower := strings.ToLower(text)
		if text == "" || strings.HasPrefix(text, "@") || strings.Trim(text, "-=*#~ ") == "" ||
			strings.Contains(lower, "coding") || strings.HasPrefix(lower, "shellcheck") || strings.HasPrefix(lower, "vim:") {
			continue
		}
		if r := []rune(text); len(r) > 120 {
			text = string(r[:120]) + "…"
		}
		return text
	}
	return ""
}

// detectLanguage infers the scripting language from shebang or file extension.
func detectLanguage(path string) string {
	meta, _ := readMetadata(path, false)
	return meta.Language
}

func languageFromHeader(path, first string) string {
	ext := strings.ToLower(path)
	switch {
	case strings.HasSuffix(ext, ".py"):
		return "python"
	case strings.HasSuffix(ext, ".sh") || strings.HasSuffix(ext, ".bash"):
		return "shell"
	case strings.HasSuffix(ext, ".rb"):
		return "ruby"
	case strings.HasSuffix(ext, ".js"):
		return "node"
	}

	if !strings.HasPrefix(first, "#!") {
		return "binary"
	}
	// e.g. "#!/usr/bin/env python3" → fields: ["/usr/bin/env", "python3"]
	fields := strings.Fields(first[2:])
	if len(fields) == 0 {
		return "binary"
	}
	// When the interpreter is `env`, the real interpreter is the next word.
	interp := strings.ToLower(filepath.Base(fields[0]))
	if interp == "env" && len(fields) > 1 {
		interp = strings.ToLower(filepath.Base(fields[1]))
	}
	switch {
	case strings.HasPrefix(interp, "python"):
		return "python"
	case interp == "bash" || interp == "sh" || interp == "zsh" || interp == "dash":
		return "shell"
	case strings.HasPrefix(interp, "ruby"):
		return "ruby"
	case interp == "node" || strings.HasPrefix(interp, "node"):
		return "node"
	default:
		return "shell"
	}
}
