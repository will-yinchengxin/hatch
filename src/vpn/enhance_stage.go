package vpn

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// ─── Stage replay (mirrors Clash Verge's enhance chain) ──────────────────────

type seqStage struct {
	Prepend []any `yaml:"prepend"`
	Append  []any `yaml:"append"`
	Delete  []any `yaml:"delete"`
}

var seqField = map[string]string{"rules": "rules", "proxies": "proxies", "groups": "proxy-groups"}

func checkEnhanceSyntax(kind, content string) error {
	if kind == "script" {
		if !regexp.MustCompile(`function\s+main\s*\(`).MatchString(content) {
			return errors.New("脚本必须定义 function main(config, profileName) 并返回 config")
		}
		return nil
	}
	var root map[string]any
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		return fmt.Errorf("YAML 格式错误: %w", err)
	}
	field, isSeq := seqField[kind]
	if !isSeq {
		return nil
	}
	for k, v := range root {
		if k != "prepend" && k != "append" && k != "delete" {
			return fmt.Errorf("%s 文件只能包含 prepend / append / delete，发现了「%s」", enhanceInfo[kind].Label, k)
		}
		if v != nil {
			if _, ok := v.([]any); !ok {
				return fmt.Errorf("%s 必须是列表", k)
			}
		}
	}
	st, _ := parseSeqStage(content)
	for _, list := range [][]any{st.Prepend, st.Append} {
		for _, it := range list {
			switch field {
			case "rules":
				s, ok := it.(string)
				if !ok {
					return fmt.Errorf("规则必须是字符串，如 DOMAIN-SUFFIX,example.com,DIRECT")
				}
				if _, err := normalizeRule(ParseRule(s)); err != nil {
					return fmt.Errorf("规则「%s」无效: %v", s, err)
				}
			default:
				mp, ok := it.(map[string]any)
				if !ok || nameOf(mp) == "" || mp["type"] == nil {
					return fmt.Errorf("%s 的每一项都必须包含 name 和 type", enhanceInfo[kind].Label)
				}
			}
		}
	}
	return nil
}

func parseSeqStage(content string) (seqStage, error) {
	var st seqStage
	err := yaml.Unmarshal([]byte(content), &st)
	return st, err
}

func seqKey(field string, it any) string {
	if field == "rules" {
		if s, ok := it.(string); ok {
			return canonicalRule(s)
		}
		return ""
	}
	if s, ok := it.(string); ok { // delete lists hold names
		return s
	}
	return nameOf(it)
}

// applySeq returns prepend + (list − delete) + append.
func applySeq(field string, list []any, st seqStage) []any {
	del := map[string]bool{}
	for _, d := range st.Delete {
		del[seqKey(field, d)] = true
	}
	out := append([]any{}, st.Prepend...)
	for _, it := range list {
		if !del[seqKey(field, it)] {
			out = append(out, it)
		}
	}
	return append(out, st.Append...)
}

// stripSeq removes a previously applied prepend prefix / append suffix.
func stripSeq(field string, list []any, st seqStage) []any {
	match := func(part []any, want []any) bool {
		if len(want) > len(part) {
			return false
		}
		for i := range want {
			if seqKey(field, part[i]) != seqKey(field, want[i]) {
				return false
			}
		}
		return true
	}
	if match(list, st.Prepend) {
		list = list[len(st.Prepend):]
	}
	if n := len(st.Append); n > 0 && len(list) >= n && match(list[len(list)-n:], st.Append) {
		list = list[:len(list)-n]
	}
	return list
}

// applyStage applies one stage to a base config (non-current subscriptions).
func applyStage(kind string, cfg map[string]any, content string) (map[string]any, error) {
	switch kind {
	case "merge":
		var mp map[string]any
		if err := yaml.Unmarshal([]byte(content), &mp); err != nil {
			return nil, err
		}
		deepMerge(cfg, mp)
		return cfg, nil
	case "script":
		return runScript(content, cfg)
	default:
		field := seqField[kind]
		st, err := parseSeqStage(content)
		if err != nil {
			return nil, err
		}
		cfg[field] = applySeq(field, seqOf(cfg[field]), st)
		return cfg, nil
	}
}

// replayStage swaps the old stage for the new one on the running config.
// precise=false means the old stage's effect cannot be fully undone here.
func replayStage(kind string, runtime map[string]any, oldContent, newContent string) (map[string]any, bool, error) {
	switch kind {
	case "merge":
		var oldMp, newMp map[string]any
		_ = yaml.Unmarshal([]byte(oldContent), &oldMp)
		if err := yaml.Unmarshal([]byte(newContent), &newMp); err != nil {
			return nil, false, err
		}
		precise := true
		newPaths := keyPaths(newMp, "")
		for path := range keyPaths(oldMp, "") {
			if !newPaths[path] {
				precise = false
			}
		}
		deepMerge(runtime, newMp)
		return runtime, precise, nil
	case "script":
		out, err := runScript(newContent, runtime)
		return out, scriptIsTemplate(oldContent), err
	default:
		field := seqField[kind]
		oldSt, _ := parseSeqStage(oldContent)
		newSt, err := parseSeqStage(newContent)
		if err != nil {
			return nil, false, err
		}
		keep := map[string]bool{}
		for _, d := range newSt.Delete {
			keep[seqKey(field, d)] = true
		}
		precise := true
		for _, d := range oldSt.Delete {
			if !keep[seqKey(field, d)] {
				precise = false // a previously deleted item cannot be restored here
			}
		}
		runtime[field] = applySeq(field, stripSeq(field, seqOf(runtime[field]), oldSt), newSt)
		return runtime, precise, nil
	}
}

func deepMerge(dst, src map[string]any) {
	for k, v := range src {
		sm, sok := v.(map[string]any)
		dm, dok := dst[k].(map[string]any)
		if sok && dok {
			deepMerge(dm, sm)
			continue
		}
		dst[k] = v
	}
}

func keyPaths(m map[string]any, prefix string) map[string]bool {
	out := map[string]bool{}
	for k, v := range m {
		p := prefix + "/" + k
		if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
			for sp := range keyPaths(sub, p) {
				out[sp] = true
			}
			continue
		}
		out[p] = true
	}
	return out
}

func scriptIsTemplate(code string) bool {
	code = regexp.MustCompile(`//[^\n]*`).ReplaceAllString(code, "")
	code = strings.Join(strings.Fields(code), "")
	return code == "" || code == "functionmain(config,profileName){returnconfig;}" || code == "functionmain(config){returnconfig;}"
}
