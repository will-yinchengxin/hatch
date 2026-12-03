package vpn

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ─── Effects ─────────────────────────────────────────────────────────────────

// describeEffects lists, in plain words, how the final config changes.
func describeEffects(before, after map[string]any) []string {
	var out []string
	named := func(field, label string) {
		b, a := indexByName(seqOf(before[field])), indexByName(seqOf(after[field]))
		var added, removed, changed []string
		for _, n := range sortedKeys(a) {
			if _, ok := b[n]; !ok {
				added = append(added, n)
			} else if !reflect.DeepEqual(b[n], a[n]) {
				changed = append(changed, n)
			}
		}
		for _, n := range sortedKeys(b) {
			if _, ok := a[n]; !ok {
				removed = append(removed, n)
			}
		}
		if len(added) > 0 {
			out = append(out, fmt.Sprintf("新增%s %d 个：%s", label, len(added), listPreview(added)))
		}
		if len(removed) > 0 {
			out = append(out, fmt.Sprintf("删除%s %d 个：%s", label, len(removed), listPreview(removed)))
		}
		if len(changed) > 0 {
			out = append(out, fmt.Sprintf("修改%s %d 个：%s", label, len(changed), listPreview(changed)))
		}
	}
	named("proxies", "节点")
	named("proxy-groups", "策略组")

	br, ar := ruleSet(seqOf(before["rules"])), ruleSet(seqOf(after["rules"]))
	var addR, delR []string
	for _, r := range seqOf(after["rules"]) {
		if s := canonicalRule(fmt.Sprint(r)); !br[s] {
			addR = append(addR, s)
		}
	}
	for _, r := range seqOf(before["rules"]) {
		if s := canonicalRule(fmt.Sprint(r)); !ar[s] {
			delR = append(delR, s)
		}
	}
	if len(addR) > 0 {
		out = append(out, fmt.Sprintf("新增规则 %d 条：%s", len(addR), listPreview(addR)))
	}
	if len(delR) > 0 {
		out = append(out, fmt.Sprintf("删除规则 %d 条：%s", len(delR), listPreview(delR)))
	}
	if len(addR) == 0 && len(delR) == 0 && !reflect.DeepEqual(before["rules"], after["rules"]) {
		out = append(out, "调整了规则顺序")
	}

	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	var other []string
	for k := range keys {
		if k == "proxies" || k == "proxy-groups" || k == "rules" {
			continue
		}
		if !reflect.DeepEqual(before[k], after[k]) {
			other = append(other, k)
		}
	}
	sort.Strings(other)
	for _, k := range other {
		out = append(out, "修改配置项「"+k+"」"+fieldDiffHint(before[k], after[k]))
	}
	return out
}

func fieldDiffHint(b, a any) string {
	bm, bok := b.(map[string]any)
	am, aok := a.(map[string]any)
	if !bok || !aok {
		if !aok && a != nil {
			return fmt.Sprintf("：%v → %v", shortVal(b), shortVal(a))
		}
		return ""
	}
	var keys []string
	for k := range am {
		if !reflect.DeepEqual(bm[k], am[k]) {
			keys = append(keys, k)
		}
	}
	for k := range bm {
		if _, ok := am[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return "（" + listPreview(keys) + "）"
}

func shortVal(v any) string {
	if v == nil {
		return "无"
	}
	s := fmt.Sprint(v)
	if len([]rune(s)) > 40 {
		s = string([]rune(s)[:40]) + "…"
	}
	return s
}

func listPreview(items []string) string {
	const max = 5
	if len(items) <= max {
		return strings.Join(items, "、")
	}
	return strings.Join(items[:max], "、") + fmt.Sprintf(" 等 %d 个", len(items))
}

func ruleSet(list []any) map[string]bool {
	out := map[string]bool{}
	for _, r := range list {
		out[canonicalRule(fmt.Sprint(r))] = true
	}
	return out
}

func indexByName(list []any) map[string]any {
	out := map[string]any{}
	for _, it := range list {
		if n := nameOf(it); n != "" {
			out[n] = it
		}
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ─── Generic config helpers ──────────────────────────────────────────────────

func loadConfigMap(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var mp map[string]any
	if err := yaml.Unmarshal(data, &mp); err != nil {
		return nil, err
	}
	if mp == nil {
		mp = map[string]any{}
	}
	return mp, nil
}

func cloneMap(m map[string]any) map[string]any {
	data, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	if out == nil {
		out = map[string]any{}
	}
	return normalizeNumbers(out).(map[string]any)
}

// normalizeNumbers turns JSON float64s that are whole numbers back into ints so
// re-encoded YAML keeps "port: 7890" instead of "port: 7890.0"-like values and
// DeepEqual comparisons against YAML-decoded configs stay meaningful.
func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = normalizeNumbers(x)
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = normalizeNumbers(x)
		}
		return t
	case float64:
		if t == float64(int64(t)) {
			return int(t)
		}
	}
	return v
}

func seqOf(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func nameOf(v any) string {
	if mp, ok := v.(map[string]any); ok {
		if n, ok := mp["name"].(string); ok {
			return n
		}
	}
	return ""
}

func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if i := strings.Index(s, "\n"); i >= 0 {
			s = s[i+1:]
		}
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	return s
}

// lineDiff is a small LCS line diff for the preview (files here are short).
func lineDiff(a, b string) []DiffLine {
	al := strings.Split(strings.TrimRight(a, "\n"), "\n")
	bl := strings.Split(strings.TrimRight(b, "\n"), "\n")
	if len(al)*len(bl) > 4_000_000 {
		return []DiffLine{{Op: " ", Text: "（文件较长，未显示逐行差异）"}}
	}
	n, m := len(al), len(bl)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if al[i] == bl[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	var out []DiffLine
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case al[i] == bl[j]:
			out = append(out, DiffLine{" ", al[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, DiffLine{"-", al[i]})
			i++
		default:
			out = append(out, DiffLine{"+", bl[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, DiffLine{"-", al[i]})
	}
	for ; j < m; j++ {
		out = append(out, DiffLine{"+", bl[j]})
	}
	return out
}
