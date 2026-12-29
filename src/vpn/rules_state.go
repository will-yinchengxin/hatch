package vpn

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"hatch/core/fsutil"
	"hatch/core/strutil"

	"gopkg.in/yaml.v3"
)

// ReadRules loads the editable state for the current subscription.
func (m Manager) ReadRules() (RulesState, error) { return m.readRules(nil) }

func (m Manager) readRules(snapshot *ruleSnapshot) (RulesState, error) {
	ctx, err := m.currentEnhance()
	if err != nil {
		return RulesState{}, err
	}
	ef, err := readEnhanceFiles(ctx)
	if err != nil {
		return RulesState{}, err
	}
	sub, err := readSubscription(ctx.subPath)
	if err != nil {
		return RulesState{}, err
	}
	runtimeDoc, runtime, runtimeGroups, err := readRuntime(ctx.runtimePath)
	if err != nil {
		return RulesState{}, err
	}

	st := RulesState{
		Draft:              ef.draft,
		ProfileUID:         ctx.profile.UID,
		ProfileName:        strutil.OrDefault(ctx.profile.Name, ctx.profile.File),
		RulesFile:          filepath.Base(ctx.rulesPath),
		MergeFile:          filepath.Base(ctx.mergePath),
		RuleTypes:          ruleTypes,
		SubscriptionFakeIP: append([]string{}, sub.fakeIP...),
		FakeIPOverridden:   ef.fakeIPSet,
		DeleteCount:        ef.deleteCount,
		Warnings:           []string{},
		MissingFakeIP:      []string{},
	}
	if ctx.rulesPath == "" {
		st.RulesFile = ""
		st.Warnings = append(st.Warnings, "当前订阅没有关联「规则增强」文件，分流规则暂不能保存。请在 Clash Verge 的订阅卡片上右键 →「编辑规则」打开一次后再回来。")
	}
	if ctx.mergePath == "" {
		st.MergeFile = ""
		st.Warnings = append(st.Warnings, "当前订阅没有关联「覆写 (Merge)」文件，Hosts / DNS 设置暂不能保存。请在 Clash Verge 的订阅卡片上右键 →「编辑覆写」打开一次后再回来。")
	}
	if !ef.fakeIPSet {
		for _, v := range sub.fakeIP {
			st.Draft.FakeIPFilter = append(st.Draft.FakeIPFilter, FakeIPEntry{Value: v})
		}
	} else {
		have := map[string]bool{}
		for _, f := range ef.draft.FakeIPFilter {
			have[f.Value] = true
		}
		for _, v := range sub.fakeIP {
			if !have[v] {
				st.MissingFakeIP = append(st.MissingFakeIP, v)
			}
		}
	}

	if runtimeDoc != nil {
		tun := mapGet(runtimeDoc.Content[0], "tun")
		st.TunEnabled = mapGet(tun, "enable") != nil && mapGet(tun, "enable").Value == "true"
	}
	st.Groups = runtimeGroups
	if len(st.Groups) == 0 {
		st.Groups = sub.groups
	}
	if st.Groups == nil {
		st.Groups = []string{}
	}
	middle := sub.rules
	if len(runtime) > 0 {
		middle = stripCustom(runtime, ruleStrings(ef.draft.Prepend), ruleStrings(ef.draft.Append))
	}
	if snapshot != nil {
		d, _ := NormalizeDraft(st.Draft)
		*snapshot = newRuleSnapshot(d, middle)
		return st, nil
	}
	st.SubscriptionRuleCount = len(middle)
	if n := len(middle); n > 0 {
		t := strings.ToUpper(splitRule(middle[n-1])[0])
		st.SubscriptionEndsMatch = t == "MATCH" || t == "FINAL"
	}
	if override, err := m.vergeDNSOverride(); err != nil {
		return RulesState{}, err
	} else if override {
		st.Warnings = append(st.Warnings, "Clash Verge 已开启「DNS 覆写」，DNS 相关设置可能以 Clash Verge 设置页里的 DNS 配置为准。")
	}
	_, apiErr := m.queryAPI("/version")
	st.CoreReachable = apiErr == nil
	return st, nil
}

// ─── Save ────────────────────────────────────────────────────────────────────

var rulesWriteMu sync.Mutex

// SaveRules validates the draft, hot-reloads it into the running core and then
// writes the enhancement files (with backups). When the core is not running the
// files are still written and take effect on Clash Verge's next start.
func (m Manager) SaveRules(d RulesDraft) (RulesSaveResult, error) {
	defer m.beginStatusChange()()
	rulesWriteMu.Lock()
	defer rulesWriteMu.Unlock()
	res := RulesSaveResult{Issues: []RuleIssue{}, Warnings: []string{}}
	ctx, err := m.currentEnhance()
	if err != nil {
		return res, err
	}
	old, err := readEnhanceFiles(ctx)
	if err != nil {
		return res, err
	}
	nd, issues := NormalizeDraft(d)
	if len(issues) > 0 {
		res.Issues = issues
		res.Message = fmt.Sprintf("有 %d 处需要修改，未保存", len(issues))
		return res, nil
	}
	sub, err := readSubscription(ctx.subPath)
	if err != nil {
		return res, err
	}
	override, err := m.vergeDNSOverride()
	if err != nil {
		return res, err
	}

	rulesChanged := !sameStrings(ruleStrings(old.draft.Prepend), ruleStrings(nd.Prepend)) ||
		!sameStrings(ruleStrings(old.draft.Append), ruleStrings(nd.Append)) ||
		!sameNotes(old.draft.Prepend, nd.Prepend) || !sameNotes(old.draft.Append, nd.Append)
	if rulesChanged && ctx.rulesPath == "" {
		return res, errors.New("当前订阅没有关联规则增强文件：请先在 Clash Verge 中对该订阅「编辑规则」一次")
	}

	// fake-ip-filter: a list identical to the subscription's means "no override".
	newFake := fakeIPValues(nd.FakeIPFilter)
	writeFake := !(sub.hasFakeIP && sameStrings(newFake, sub.fakeIP)) && len(newFake) > 0
	mergeChanged := !sameHosts(old.draft.Hosts, nd.Hosts) || !samePolicy(old.draft.DNSPolicy, nd.DNSPolicy) ||
		writeFake != old.fakeIPSet || (writeFake && !sameFakeIP(old.draft.FakeIPFilter, nd.FakeIPFilter))
	if mergeChanged && ctx.mergePath == "" {
		return res, errors.New("当前订阅没有关联覆写文件：请先在 Clash Verge 中对该订阅「编辑覆写」一次")
	}
	tunChanged := !sameStrings(tunValues(old.draft.TunExclude), tunValues(nd.TunExclude))
	if !rulesChanged && !mergeChanged && !tunChanged {
		res.Saved = true
		res.Message = "没有需要保存的修改"
		return res, nil
	}

	var rulesBytes, mergeBytes, clashBytes []byte
	if tunChanged {
		tun := mapOf(old.clashDoc.Content[0], "tun")
		if len(nd.TunExclude) == 0 {
			mapDel(tun, "route-exclude-address")
		} else {
			mapSet(tun, "route-exclude-address", seqNode(tunValues(nd.TunExclude), nil))
		}
		if clashBytes, err = encodeYAMLDoc(old.clashDoc); err != nil {
			return res, err
		}
	}
	if rulesChanged {
		applyRulesDoc(old.rulesDoc, nd)
		if rulesBytes, err = encodeYAMLDoc(old.rulesDoc); err != nil {
			return res, err
		}
	}
	if mergeChanged {
		applyMergeDoc(old.mergeDoc, nd, writeFake)
		if mergeBytes, err = encodeYAMLDoc(old.mergeDoc); err != nil {
			return res, err
		}
	}

	// Hot reload: patch the generated runtime and hand it to the core first.
	runtimeDoc, _, _, err := readRuntime(ctx.runtimePath)
	if err != nil {
		return res, err
	}
	ep, err := m.runtimeEndpoint()
	if err != nil {
		return res, err
	}
	var previous []byte
	if ep != nil {
		previous, err = runtimePayload(runtimeDoc, ep.key.socket)
		if err != nil {
			return res, err
		}
	}
	var runtimeBytes []byte
	if runtimeDoc != nil {
		patchRuntime(runtimeDoc.Content[0], old, nd, writeFake, sub)
		if res.Applied, runtimeBytes, err = m.applyRuntimeAt(runtimeDoc, ep); err != nil {
			return res, err
		}
	}

	if !res.Applied {
		runtimeBytes = nil
	}
	writes := []ruleWrite{
		{path: ctx.rulesPath, data: rulesBytes},
		{path: ctx.mergePath, data: mergeBytes},
		{path: ctx.clashPath, data: clashBytes},
		{path: ctx.runtimePath, data: runtimeBytes},
	}
	if err := commitRules(writes); err != nil {
		if res.Applied {
			if undo := ep.reloadCore(previous); undo != nil {
				return res, errors.Join(err, fmt.Errorf("内核回滚失败: %w", undo))
			}
			res.Applied = false
		}
		return res, err
	}
	res.Saved = true
	if res.Applied {
		res.Message = "已保存并立即生效"
	} else {
		res.Message = "已保存。Clash Verge 内核未运行，下次启动 Clash Verge 时生效"
	}
	if tunChanged {
		res.Warnings = append(res.Warnings, "TUN 排除网段写入了 Clash Verge 的 config.yaml；若 Clash Verge 运行中又在其设置里改动 TUN，会以它为准")
	}
	if override && mergeChanged {
		res.Warnings = append(res.Warnings, "Clash Verge 开启了「DNS 覆写」，DNS 设置可能被它覆盖")
	}
	return res, nil
}

type ruleWrite struct {
	path   string
	data   []byte
	backup string
}

// Back up every affected file after core validation and before the first
// replacement. A newly created file has no backup and is removed on rollback.
func commitRules(writes []ruleWrite) error {
	for i, w := range writes {
		if w.data == nil {
			continue
		}
		backup, err := fsutil.Backup(w.path)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("备份 %s: %w", w.path, err)
		}
		writes[i].backup = backup
	}
	for i, w := range writes {
		if w.data == nil {
			continue
		}
		if err := fsutil.ReplaceFile(w.path, w.data, 0600); err != nil {
			failure := fmt.Errorf("写入 %s 失败: %w", w.path, err)
			for j := i - 1; j >= 0; j-- {
				prev := writes[j]
				if prev.data == nil {
					continue
				}
				var undo error
				if prev.backup == "" {
					undo = os.Remove(prev.path)
				} else {
					var b []byte
					b, undo = os.ReadFile(prev.backup)
					if undo == nil {
						undo = fsutil.ReplaceFile(prev.path, b, 0600)
					}
				}
				if undo != nil {
					failure = errors.Join(failure, fmt.Errorf("回滚 %s: %w", prev.path, undo))
				}
			}
			return failure
		}
	}
	return nil
}

func tunValues(list []TunEntry) []string {
	out := make([]string, 0, len(list))
	for _, t := range list {
		out = append(out, t.Value)
	}
	return out
}

// applyRuntime hands a patched runtime config to the running core (PUT
// /configs payload, socket pinned to the live one). When the core is not
// running the config is checked with `verge-mihomo -t` instead. It returns
// whether the core now runs it and the bytes to store as clash-verge.yaml.
func (m Manager) applyRuntime(runtimeDoc *yaml.Node) (bool, []byte, error) {
	ep, err := m.runtimeEndpoint()
	if err != nil {
		return false, nil, err
	}
	return m.applyRuntimeAt(runtimeDoc, ep)
}

func runtimePayload(doc *yaml.Node, socket string) ([]byte, error) {
	if ctl := mapGet(doc.Content[0], "external-controller-unix"); ctl != nil {
		orig := ctl.Value
		defer func() { ctl.Value = orig }()
		ctl.Value = socket
	}
	return encodeYAMLDoc(doc)
}

func (m Manager) applyRuntimeAt(runtimeDoc *yaml.Node, ep *coreEndpoint) (bool, []byte, error) {
	runtimeBytes, err := encodeYAMLDoc(runtimeDoc)
	if err != nil {
		return false, nil, err
	}
	if ep == nil {
		return false, nil, m.testConfig(runtimeBytes)
	}
	payload, err := runtimePayload(runtimeDoc, ep.key.socket)
	if err != nil {
		return false, nil, err
	}
	switch err := ep.reloadCore(payload); {
	case err == nil:
		return true, runtimeBytes, nil
	case errors.Is(err, errCoreUnreachable):
		if err := m.testConfig(runtimeBytes); err != nil {
			return false, nil, err
		}
		return false, nil, nil
	default:
		return false, nil, err
	}
}

func sameNotes(a, b []RuleItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Note != b[i].Note {
			return false
		}
	}
	return true
}

func sameHosts(a, b []HostEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Domain != b[i].Domain || strings.Join(splitList(a[i].Value), ",") != strings.Join(splitList(b[i].Value), ",") || a[i].Note != b[i].Note {
			return false
		}
	}
	return true
}

func samePolicy(a, b []DNSPolicyEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Domain != b[i].Domain || strings.Join(splitList(a[i].Server), ",") != strings.Join(splitList(b[i].Server), ",") || a[i].Note != b[i].Note {
			return false
		}
	}
	return true
}

func sameFakeIP(a, b []FakeIPEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
