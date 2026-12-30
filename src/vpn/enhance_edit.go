package vpn

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ─── AI edits of enhancement files (订阅 → 你对这个订阅做的自定义) ─────────────
//
// An edit is only offered when it is *effective*: Hatch replays the file's
// Clash Verge stage (merge / script / rules / proxies / groups) on the real
// config, describes what changes in the final config, rejects edits that change
// nothing, and validates the result with `verge-mihomo -t`. Applying hot-reloads
// the core when the replay is exact (otherwise the file is saved and Clash
// Verge applies it the next time it regenerates).

type EnhanceInfo struct {
	ProfileUID  string   `json:"profileUid,omitempty"`
	ContentHash string   `json:"contentHash,omitempty"`
	File        string   `json:"file"`
	Kind        string   `json:"kind"`  // merge | script | rules | proxies | groups
	Scope       string   `json:"scope"` // current | global | other
	Label       string   `json:"label"`
	Desc        string   `json:"desc"`
	Effect      string   `json:"effect"`
	Examples    []string `json:"examples"`
}

type DiffLine struct {
	Op   string `json:"op"` // " " | "+" | "-"
	Text string `json:"text"`
}

type EnhanceEditPreview struct {
	ProfileUID  string     `json:"profileUid,omitempty"`
	ContentHash string     `json:"contentHash,omitempty"`
	File        string     `json:"file"`
	Kind        string     `json:"kind"`
	Content     string     `json:"content"`
	Diff        []DiffLine `json:"diff"`
	Effects     []string   `json:"effects"`
	Live        bool       `json:"live"` // applying hot-reloads the running core
	Note        string     `json:"note"`
}

// enhanceInfo is the plain-language explanation shown for each enhancement row.
var enhanceInfo = map[string]EnhanceInfo{
	"rules": {Label: "分流规则",
		Desc:     "在订阅规则之前插入你自己的规则，决定哪些网站、IP、应用直连、走代理或被拦截。",
		Effect:   "命中第一条规则就停止，所以这里的规则总是比订阅规则优先。",
		Examples: []string{"让 notion.so 和 figma.com 走代理", "删除所有指向 REJECT 的规则", "让 *.corp.com 直连"}},
	"merge": {Label: "Hosts / DNS 覆写",
		Desc:     "按字段覆盖订阅里的配置，常用来设置 hosts、DNS、Fake-IP 过滤、日志级别等。",
		Effect:   "映射会逐层合并，列表会整体替换订阅里的同名列表。",
		Examples: []string{"把日志级别改成 warning", "让 git.corp.com 解析到 10.0.0.8", "关闭 IPv6"}},
	"script": {Label: "脚本",
		Desc:     "用 JavaScript 在订阅加载后批量加工整份配置，适合按名字批量改名、筛选节点、动态生成策略组等复杂需求。",
		Effect:   "每次生成配置时运行 main(config)，返回的 config 即最终配置。",
		Examples: []string{"给所有节点名加上国旗 emoji", "删除名字包含「防失联」的节点", "新增一个只包含香港节点的策略组"}},
	"proxies": {Label: "额外节点",
		Desc:     "在订阅之外追加你自己的节点（如自建服务器），或删除订阅里不想要的节点。",
		Effect:   "prepend / append 添加节点，delete 按名字删除节点。",
		Examples: []string{"删除名字是「防失联 ftqfabu.com」的节点", "添加一个 SOCKS5 节点 127.0.0.1:1080，名字叫「本地代理」"}},
	"groups": {Label: "额外策略组",
		Desc:     "新增或删除策略组，例如「AI 专用」「流媒体」，把挑选出的节点组合起来给规则使用。",
		Effect:   "prepend / append 添加策略组，delete 按名字删除策略组。",
		Examples: []string{"新增「AI 专用」策略组，包含所有美国节点", "新增自动测速的「香港自动」策略组"}},
}

// enhanceTarget is one enhancement file resolved against profiles.yaml.
type enhanceTarget struct {
	dir         string
	item        profileItem
	path        string
	scope       string
	owner       profileItem // subscription owning it (scope current / other)
	runtime     string      // clash-verge.yaml
	runtimeData []byte
	current     string
	activeFile  string
}

func (m Manager) findEnhance(file string) (enhanceTarget, error) {
	if !safeProfilePath(file) {
		return enhanceTarget{}, fmt.Errorf("非法文件名: %s", file)
	}
	dir, meta, err := m.readProfilesMeta()
	if err != nil {
		return enhanceTarget{}, err
	}
	var item *profileItem
	for i := range meta.Items {
		if meta.Items[i].File == file {
			item = &meta.Items[i]
		}
	}
	if item == nil {
		return enhanceTarget{}, fmt.Errorf("profiles.yaml 中没有 %s", file)
	}
	if _, ok := enhanceInfo[item.Type]; !ok {
		return enhanceTarget{}, errors.New("只能修改订阅的增强文件（规则 / 覆写 / 脚本 / 节点 / 策略组）")
	}
	t := enhanceTarget{current: meta.Current, dir: dir, item: *item, path: filepath.Join(dir, "profiles", file), scope: "global",
		runtime: filepath.Join(dir, "clash-verge.yaml")}
	for _, sub := range meta.Items {
		if sub.UID == meta.Current {
			t.activeFile = sub.File
		}
		o := sub.Option
		for _, uid := range []string{o.Merge, o.Script, o.Rules, o.Proxies, o.Groups} {
			if uid != "" && uid == item.UID && t.scope != "current" {
				t.owner = sub
				t.scope = "other"
				if sub.UID == meta.Current {
					t.scope = "current"
				}
			}
		}
	}
	return t, nil
}

// EnhanceInfo explains one enhancement file (what it is, what it does).
func (m Manager) EnhanceInfo(file string) (EnhanceInfo, error) {
	t, err := m.findEnhance(file)
	if err != nil {
		return EnhanceInfo{}, err
	}
	info, _, err := t.readInfo()
	return info, err
}

func (t enhanceTarget) readInfo() (EnhanceInfo, []byte, error) {
	data, err := readOptional(t.path)
	if err != nil {
		return EnhanceInfo{}, nil, err
	}
	info := enhanceInfo[t.item.Type]
	info.File, info.Kind, info.Scope = t.item.File, t.item.Type, t.scope
	info.ProfileUID = t.current
	// A byte-identical enhancement can be relinked while the preview is open.
	token := fmt.Sprintf("%q %q %q %q %q %q %t %x", t.path, t.item.UID, t.item.Type, t.owner.UID, t.current, t.scope, data != nil, sha256.Sum256(data))
	if t.scope != "other" && t.activeFile != "" {
		if !safeProfilePath(t.activeFile) {
			return EnhanceInfo{}, nil, errors.New("当前订阅文件名无效")
		}
		sub, err := readOptional(filepath.Join(t.dir, "profiles", t.activeFile))
		if err != nil {
			return EnhanceInfo{}, nil, err
		}
		token += fmt.Sprintf(" %q %t %x", t.activeFile, sub != nil, sha256.Sum256(sub))
	}
	info.ContentHash = fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	return info, data, nil
}

// EnhanceAIContext is what the AI needs to write a valid edit.
type EnhanceAIContext struct {
	Info    EnhanceInfo
	Content string
	Groups  []string
	Proxies []string
}

func (m Manager) EnhanceAIContext(file string) (EnhanceAIContext, error) {
	t, err := m.findEnhance(file)
	if err != nil {
		return EnhanceAIContext{}, err
	}
	info, data, err := t.readInfo()
	if err != nil {
		return EnhanceAIContext{}, err
	}
	ctx := EnhanceAIContext{Info: info, Content: string(data)}
	base, _ := loadConfigMap(t.runtime)
	if t.scope == "other" {
		base, _ = loadConfigMap(filepath.Join(t.dir, "profiles", t.owner.File))
	}
	for _, g := range seqOf(base["proxy-groups"]) {
		ctx.Groups = append(ctx.Groups, nameOf(g))
	}
	for _, p := range seqOf(base["proxies"]) {
		ctx.Proxies = append(ctx.Proxies, nameOf(p))
	}
	return ctx, nil
}

// PreviewEnhanceEdit validates new content and reports its real effect.
func (m Manager) PreviewEnhanceEdit(file, content string) (EnhanceEditPreview, error) {
	p, _, _, err := m.prepareEnhanceEdit(EnhanceEditRequest{File: file, Content: content}, true)
	return p, err
}

// ApplyEnhanceEdit re-validates, hot-reloads when exact, then writes the file.
func (m Manager) ApplyEnhanceEdit(file, content string) (RulesSaveResult, error) {
	return m.applyEnhanceEdit(EnhanceEditRequest{File: file, Content: content})
}

type EnhanceEditRequest struct {
	File         string `json:"file"`
	Content      string `json:"content"`
	ExpectedHash string `json:"expectedHash"`
	ProfileUID   string `json:"profileUid,omitempty"`
}

var errEnhanceChanged = errors.New("增强文件或关联订阅已在外部被修改，请重新读取后再保存")

func (m Manager) ApplyEnhanceEditChecked(edit EnhanceEditRequest) (RulesSaveResult, error) {
	if strings.TrimSpace(edit.ExpectedHash) == "" {
		return RulesSaveResult{}, errors.New("缺少增强文件版本令牌 expectedHash，请重新预览后再保存")
	}
	return m.applyEnhanceEdit(edit)
}

func (m Manager) applyEnhanceEdit(edit EnhanceEditRequest) (RulesSaveResult, error) {
	rulesWriteMu.Lock()
	defer rulesWriteMu.Unlock()
	defer m.beginStatusChange()()
	res := RulesSaveResult{Issues: []RuleIssue{}, Warnings: []string{}}
	p, after, t, err := m.prepareEnhanceEdit(edit, false)
	if err != nil {
		return res, err
	}
	check := func() error {
		current, err := m.findEnhance(edit.File)
		if err != nil {
			return err
		}
		info, _, err := current.readInfo()
		if err != nil {
			return err
		}
		if info.ContentHash != p.ContentHash {
			return errEnhanceChanged
		}
		return nil
	}
	writes := []ruleWrite{{path: t.path, data: []byte(p.Content + "\n")}}
	if p.Live {
		var node yaml.Node
		if err := node.Encode(after); err != nil {
			return res, err
		}
		doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{&node}}
		err = m.commitRuntime(&res, t.runtime, t.runtimeData, doc, writes, check)
	} else if err = check(); err == nil {
		err = commitRulesChecked(writes, check)
	}
	if err != nil {
		return res, err
	}
	res.Saved = true
	switch {
	case res.Applied:
		res.Message = "已保存并立即生效"
	case p.Live:
		res.Message = "已保存。Clash Verge 内核未运行，下次启动时生效"
	default:
		res.Message = "已保存。" + p.Note
	}
	return res, nil
}

func (m Manager) prepareEnhanceEdit(edit EnhanceEditRequest, preview bool) (EnhanceEditPreview, map[string]any, enhanceTarget, error) {
	file, content := edit.File, edit.Content
	t, err := m.findEnhance(file)
	if err != nil {
		return EnhanceEditPreview{}, nil, t, err
	}
	kind := t.item.Type
	info, oldData, err := t.readInfo()
	if err != nil {
		return EnhanceEditPreview{}, nil, t, err
	}
	if edit.ExpectedHash != "" && edit.ExpectedHash != info.ContentHash || edit.ProfileUID != "" && edit.ProfileUID != t.current {
		return EnhanceEditPreview{}, nil, t, errEnhanceChanged
	}
	oldContent := string(oldData)
	content = strings.TrimSpace(stripCodeFence(content))
	p := EnhanceEditPreview{File: file, Kind: kind, Content: content, ProfileUID: t.current, ContentHash: info.ContentHash}
	if content == strings.TrimSpace(oldContent) {
		return p, nil, t, errors.New("新内容和当前文件完全一样，没有产生任何修改")
	}
	if err := checkEnhanceSyntax(kind, content); err != nil {
		return p, nil, t, err
	}

	var before, after map[string]any
	precise := true
	if t.scope != "other" {
		t.runtimeData, err = readOptional(t.runtime)
		if err != nil {
			return p, nil, t, err
		}
		doc, err := parseYAMLDoc(t.runtime, t.runtimeData)
		if err != nil {
			return p, nil, t, err
		}
		if err := doc.Decode(&before); err != nil {
			return p, nil, t, fmt.Errorf("clash-verge.yaml 无效: %w", err)
		}
	}
	hasRuntime := len(before) > 0
	if hasRuntime {
		after, precise, err = replayStage(kind, cloneMap(before), oldContent, content)
	} else {
		if t.scope != "other" {
			ep, e := m.runtimeEndpoint()
			if e != nil {
				return p, nil, t, e
			}
			if ep != nil || t.owner.File == "" {
				return p, nil, t, errMissingRuntime
			}
		}
		base, err2 := loadConfigMap(filepath.Join(t.dir, "profiles", t.owner.File))
		if err2 != nil {
			return p, nil, t, fmt.Errorf("读取订阅配置失败: %w", err2)
		}
		if before, err = applyStage(kind, cloneMap(base), oldContent); err == nil {
			after, err = applyStage(kind, cloneMap(base), content)
		}
	}
	if err != nil {
		return p, nil, t, err
	}

	// A live apply checks directly before PUT. Run the same guard here
	// for previews and deferred edits that will not reach that point.
	if hasRuntime && (preview || !precise) {
		ep, e := m.runtimeEndpoint()
		if e != nil {
			return p, nil, t, e
		}
		if ep != nil {
			if _, e = ep.guardRuntime(before, after); e != nil {
				return p, nil, t, e
			}
		}
	}
	p.Effects = describeEffects(before, after)
	if len(p.Effects) == 0 {
		return p, nil, t, errors.New("这次修改不会让最终生效的配置发生任何变化（可能引用了不存在的节点 / 策略组，或与现有内容重复），请换个说法或补充细节")
	}
	afterBytes, err := yaml.Marshal(after)
	if err != nil {
		return p, nil, t, err
	}
	if err := m.testConfig(afterBytes); err != nil {
		return p, nil, t, err
	}
	p.Diff = lineDiff(oldContent, content)
	p.Live = hasRuntime && precise
	switch {
	case t.scope == "other":
		p.Note = "这个文件属于未在使用的订阅，切换到该订阅后生效"
	case !hasRuntime:
		p.Note = "下次启动 Clash Verge 时生效"
	case !precise:
		p.Note = "这次修改删除了之前的设置，需要在 Clash Verge 中重新激活当前订阅后才会完全生效"
	}
	return p, after, t, nil
}
