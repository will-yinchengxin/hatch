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
	sub := ef.sub
	runtimeDoc, runtime, runtimeGroups, err := readRuntime(ctx.runtimePath)
	if err != nil {
		return RulesState{}, err
	}

	st := RulesState{
		Draft:              ef.draft,
		ProfileUID:         ctx.profile.UID,
		SourceVersion:      ef.draft.SourceVersion,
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
	st.HasCatchAll = hasMatch(middle)
	if n := len(middle); n > 0 {
		t := strings.ToUpper(splitRule(middle[n-1])[0])
		st.SubscriptionEndsMatch = t == "MATCH"
	}
	if len(st.Draft.Append) > 0 && st.HasCatchAll {
		st.Warnings = append(st.Warnings, appendWarning)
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

const appendWarning = "当前订阅末尾已包含兜底规则 MATCH，追加规则放在其后不会生效，建议改放前置规则"

func hasMatch(rules []string) bool {
	for _, rule := range rules {
		kind, _, _ := strings.Cut(rule, ",")
		if strings.EqualFold(strings.TrimSpace(kind), "MATCH") {
			return true
		}
	}
	return false
}

// Serialize local file writes and mode/node switches against a full reload.
var rulesWriteMu sync.Mutex

// SaveRules validates the draft, hot-reloads it into the running core and then
// writes the enhancement files (with backups). When the core is not running the
// files are still written and take effect on Clash Verge's next start.
func (m Manager) SaveRules(d RulesDraft) (RulesSaveResult, error) {
	rulesWriteMu.Lock()
	defer rulesWriteMu.Unlock()
	defer m.beginStatusChange()()
	res := RulesSaveResult{Issues: []RuleIssue{}, Warnings: []string{}}
	ctx, err := m.enhanceForProfile(d.ProfileUID)
	if err != nil {
		return res, err
	}
	old, err := ctx.readFiles(d.SourceVersion)
	if err != nil {
		return res, err
	}
	nd, issues := NormalizeDraft(d)
	if len(issues) > 0 {
		res.Issues = issues
		res.Message = fmt.Sprintf("有 %d 处需要修改，未保存", len(issues))
		return res, nil
	}
	sub := old.sub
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

	writeFake := shouldWriteFakeIP(old, nd, sub)
	mergeChanged := !sameHosts(old.draft.Hosts, nd.Hosts) || !samePolicy(old.draft.DNSPolicy, nd.DNSPolicy) ||
		writeFake != old.fakeIPSet || (writeFake && !sameFakeIP(old.draft.FakeIPFilter, nd.FakeIPFilter))
	if mergeChanged && ctx.mergePath == "" {
		return res, errors.New("当前订阅没有关联覆写文件：请先在 Clash Verge 中对该订阅「编辑覆写」一次")
	}
	tunChanged := tunExcludesChanged(old.draft.TunExclude, nd.TunExclude)
	if len(nd.Append) > 0 && hasMatch(sub.rules) {
		res.Warnings = append(res.Warnings, appendWarning)
	}
	if !rulesChanged && !mergeChanged && !tunChanged {
		res.Saved = true
		res.SourceVersion = old.draft.SourceVersion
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

	raw, err := readOptional(ctx.runtimePath)
	if err != nil {
		return res, err
	}
	candidate, err := parseYAMLDoc(ctx.runtimePath, raw)
	if err != nil {
		return res, err
	}
	patchRuntime(candidate.Content[0], old, nd, writeFake, sub)
	writes := []ruleWrite{
		{path: ctx.rulesPath, data: rulesBytes},
		{path: ctx.mergePath, data: mergeBytes},
		{path: ctx.clashPath, data: clashBytes},
	}
	check := func() error {
		current, err := m.enhanceForProfile(ctx.profile.UID)
		if err != nil {
			return err
		}
		_, version, err := current.sources()
		if err != nil {
			return err
		}
		if old.draft.SourceVersion != version {
			return errSourcesChanged
		}
		return nil
	}
	if err := m.commitRuntime(&res, ctx.runtimePath, raw, candidate, writes, check); err != nil {
		return res, err
	}
	// Return our committed bytes only. An unrelated edit after commit must
	// invalidate the next save, never become part of the caller's token.
	for _, w := range writes {
		if w.data != nil {
			old.sources[w.path] = w.data
		}
	}
	res.SourceVersion = ctx.sourceVersion(old.sources)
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
	return commitRulesChecked(writes, nil)
}

func commitRulesChecked(writes []ruleWrite, check func() error) error {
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
	// Backup can take long enough for Verge to switch profiles. No target
	// has been replaced yet, so a conflict can still abort without undo.
	if check != nil {
		if err := check(); err != nil {
			return fmt.Errorf("%w: %w", errCommitConflict, err)
		}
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
