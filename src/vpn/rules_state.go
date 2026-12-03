package vpn

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hatch/core/fsutil"
	"hatch/core/strutil"

	"gopkg.in/yaml.v3"
)

// ReadRules loads the editable state for the current subscription.
func (m Manager) ReadRules() (RulesState, error) {
	ctx, err := m.currentEnhance()
	if err != nil {
		return RulesState{}, err
	}
	ef, err := readEnhanceFiles(ctx)
	if err != nil {
		return RulesState{}, err
	}
	sub := readSubscription(ctx.subPath)
	runtimeDoc, runtime, runtimeGroups := readRuntime(ctx.runtimePath)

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
	st.SubscriptionRuleCount = len(middle)
	if n := len(middle); n > 0 {
		t := strings.ToUpper(splitRule(middle[n-1])[0])
		st.SubscriptionEndsMatch = t == "MATCH" || t == "FINAL"
	}
	if m.vergeDNSOverride() {
		st.Warnings = append(st.Warnings, "Clash Verge 已开启「DNS 覆写」，DNS 相关设置可能以 Clash Verge 设置页里的 DNS 配置为准。")
	}
	_, apiErr := m.queryAPI("/version")
	st.CoreReachable = apiErr == nil
	return st, nil
}

// ─── Save ────────────────────────────────────────────────────────────────────

// SaveRules validates the draft, hot-reloads it into the running core and then
// writes the enhancement files (with backups). When the core is not running the
// files are still written and take effect on Clash Verge's next start.
func (m Manager) SaveRules(d RulesDraft) (RulesSaveResult, error) {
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
	sub := readSubscription(ctx.subPath)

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
	runtimeDoc, _, _ := readRuntime(ctx.runtimePath)
	var runtimeBytes []byte
	if runtimeDoc != nil {
		patchRuntime(runtimeDoc.Content[0], old, nd, writeFake, sub)
		if res.Applied, runtimeBytes, err = m.applyRuntime(runtimeDoc); err != nil {
			return res, err
		}
	}

	if rulesBytes != nil {
		if err := fsutil.WriteWithBackup(ctx.rulesPath, rulesBytes, 0o644); err != nil {
			return res, fmt.Errorf("写入规则文件失败: %w", err)
		}
	}
	if mergeBytes != nil {
		if err := fsutil.WriteWithBackup(ctx.mergePath, mergeBytes, 0o644); err != nil {
			return res, fmt.Errorf("写入覆写文件失败: %w", err)
		}
	}
	if clashBytes != nil {
		if err := fsutil.WriteWithBackup(ctx.clashPath, clashBytes, 0o644); err != nil {
			return res, fmt.Errorf("写入 config.yaml 失败: %w", err)
		}
	}
	if res.Applied && runtimeBytes != nil {
		// Keep Verge's generated file in step with what the core is now running.
		_ = os.WriteFile(ctx.runtimePath, runtimeBytes, 0o644)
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
	if m.vergeDNSOverride() && mergeChanged {
		res.Warnings = append(res.Warnings, "Clash Verge 开启了「DNS 覆写」，DNS 设置可能被它覆盖")
	}
	return res, nil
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
	runtimeBytes, err := encodeYAMLDoc(runtimeDoc)
	if err != nil {
		return false, nil, err
	}
	root := runtimeDoc.Content[0]
	socket := m.unixSocketPath()
	ctl := mapGet(root, "external-controller-unix")
	orig := ""
	if ctl != nil {
		orig, ctl.Value = ctl.Value, socket
	}
	payload, err := encodeYAMLDoc(runtimeDoc)
	if ctl != nil {
		ctl.Value = orig
	}
	if err != nil {
		return false, nil, err
	}
	switch err := reloadCore(socket, payload); {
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
