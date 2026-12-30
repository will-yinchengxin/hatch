import {
  CleanupDataDir,
  GeneratePrompt,
  GetAIProviders,
  GetAITraceStorageInfo,
  GetAITraceDetail,
  GetAITraceSummaries,
  GetDefaultPrompts,
  GetPromptTemplates,
  SaveAIProviders,
  SaveAITraceRetainDays,
  SavePromptTemplates,
  SetAIEnabled,
  TestAIConfig,
} from '../api.js';
import { createByteLRU, createKeyedLoader } from '../lib/ipc-guard.js';

// Persisted IDs include a file offset. Live Wails events carry the original
// sequence number and timestamp, so reconcile them when the head page arrives.
function traceEventKey(trace, day, sequence) {
  return JSON.stringify([day, String(sequence), trace.at, trace.op, trace.model]);
}

function persistedTraceKey(trace) {
  const [day, , sequence] = trace.id.split(':');
  return traceEventKey(trace, day, sequence);
}

function liveTraceKey(trace) {
  const now = new Date();
  const pad = part => String(part).padStart(2, '0');
  const day = `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
  return traceEventKey(trace, day, String(trace.id).replace(/^live:/, ''));
}

// Share the last confirmed duration without committing an edited settings form.
export function syncTraceRetention(vm, days) {
  if (!Number.isSafeInteger(days) || days < 1) return;
  vm.traceRetainBaseline = days;
  if (vm.aiForm) vm.aiForm.traceRetainDays = days;
  if (vm.retentionSnapshot) {
    const previous = JSON.parse(vm.retentionSnapshot);
    if (vm.retention.traceRetainDays === previous.traceRetainDays) vm.retention.traceRetainDays = days;
    previous.traceRetainDays = days;
    vm.retentionSnapshot = JSON.stringify(previous);
  }
}

// A policy commit separates both readers from all pre-commit promises.
export function invalidateRetentionReads(vm) {
  vm.retentionRevision = (vm.retentionRevision ?? 0) + 1;
  vm.invalidateTraceStorage?.();
  vm.invalidateDataInventory?.();
}

export function aiState() {
  let providerRevision = 0;
  const traceReads = createKeyedLoader();
  const traceCache = createByteLRU(8 * 1024 * 1024);
  let pageVersion = 0;
  let storageRequest = 0;
  let detailVersion = 0;
  let firstPageLoad;
  let pageLoads = 0;

  return {
    aiForm: { enabled: false, baseUrl: '', apiKey: '', model: '' },
    aiSaving: false,
    aiTesting: false,
    aiTestResult: '',

    // Multi-provider state
    aiProviders: [],
    aiProvidersLoading: false,
    providersStatus: 'idle',
    providersLoadError: '',
    activeProviderID: '',

    // v1.3+: header quick AI panel
    quickAIOpen: false,
    quickAIActiveID: '',
    quickAITraceID: null,
    providerForm: null,   // null = closed; object = editing/creating
    providerTesting: false,
    providerSaving: false,
    providerSnapshot: '',
    providerTestResult: '',

    // v1.2: prompt templates
    promptDescription: '',
    generatedPrompt: '',
    promptSource: '',
    promptGenerating: false,
    promptGenerationError: '',
    promptTemplates: {},
    promptDefaults: {},
    promptDefaultsOpen: {},
    promptSaving: false,
    promptLoading: false,
    promptSnapshot: '',
    promptOps: [
      { key: 'GeneratePrompt',             label: '功能描述生成提示词', group: '通用' },
      { key: 'SuggestSkillContent',        label: 'Skill 优化',        group: 'Skills' },
      { key: 'SuggestVocabEntry',          label: '单词补全',          group: '备忘录' },
      { key: 'SuggestScriptMeta',           label: '脚本元信息分析',   group: '脚本' },
      { key: 'SuggestScriptContent',        label: '脚本内容生成',     group: '脚本' },
      { key: 'SuggestZshrcAnnotation',      label: 'zshrc 条目备注',   group: 'Zshrc' },
      { key: 'SuggestZshrcOrganization',    label: 'zshrc 整理重排',   group: 'Zshrc' },
      { key: 'SuggestHookFromDescription',  label: 'Hook 起草',        group: 'Hooks' },
      { key: 'SuggestHookEdit',             label: 'Hook 优化',        group: 'Hooks' },
      { key: 'SuggestVPNRuleChange',        label: '一句话改分流规则', group: 'VPN' },
      { key: 'SuggestVPNEnhanceEdit',       label: '订阅增强文件修改', group: 'VPN' },
      { key: 'DiagnoseHost',                label: 'AI 状态诊断',     group: '主机' },
      { key: 'TestAIConfig',                label: '配置连通性测试',   group: '系统' },
    ],

    // AI trace log
    aiTraces: [],
    aiTraceID: null,
    aiTraceDetail: null,
    aiTraceDetailBusy: false,
    aiTraceDetailError: '',
    aiTraceCursor: '',
    aiTracePageBusy: false,
    aiTracePageError: '',
    aiTraceFailedCursor: '',
    aiTraceStorage: null,
    aiRetainDaysSaving: false,
    traceRetainBaseline: null,
    retentionRevision: 0,
    aiTraceCollapsed: true,

    // AI sub-navigation
    aiSubTab: 'overview',

    aiOpLabel(op) {
      return this.promptOps.find(entry => entry.key === op)?.label || op;
    },

    get aiReady() {
      if (!this.aiForm.enabled) return false;
      if (this.aiProviders.length > 0 && this.activeProviderID) {
        const p = this.aiProviders.find(p => p.id === this.activeProviderID);
        return !!(p && p.baseUrl && p.apiKey && p.model);
      }
      return !!(this.aiForm.baseUrl && this.aiForm.apiKey && this.aiForm.model);
    },

    get activeProvider() {
      return this.aiProviders.find(p => p.id === this.activeProviderID) || null;
    },

    get quickAIActiveLabel() {
      const status = this.quickAIStatusBadge;
      if (!status) return '✦ AI';
      if (status.tone !== 'ready') return `✦ AI · ${status.text}`;
      const p = this.activeProvider;
      return `✦ AI · ${p.model || p.name || '未命名'}`;
    },

    get quickAIStatusBadge() {
      if (this.providersStatus !== 'loaded') return null;
      if (!this.aiForm.enabled) return { text: '已停用', tone: 'paused' };
      if (!this.activeProvider) return { text: '未配置', tone: 'empty' };
      return this.aiReady ? { text: '已就绪', tone: 'ready' } : { text: '待完善', tone: 'empty' };
    },

    get quickAITitle() {
      const status = this.quickAIStatusBadge;
      if (status?.tone === 'paused') return 'Hatch 内置 AI 已停用 — 点击切换模型或前往开启';
      if (status?.text === '待完善') return 'Hatch 内置 AI 待完善 — 点击补全服务地址、API 密钥和模型';
      if (status?.tone === 'empty') return '未配置 Hatch 内置 AI 模型 — 点击前往配置';
      const p = this.activeProvider;
      const model = p ? `（${p.name || '未命名'}${p.model ? ` · ${p.model}` : ''}）` : '';
      return `Hatch 内置 AI${model} — 为脚本、VPN 规则、主机诊断、单词补全等内置能力提供模型。点击查看能力与模型设置。`;
    },

    get quickAICapabilities() {
      return [
        { tab: 'scripts', label: '工作台', description: '脚本起草改写、元信息补全' },
        { tab: 'ai', sub: 'prompts', label: 'AI 中心', description: '提示词生成、Skill 与 Hook 优化' },
        { tab: 'vpn', sub: 'rules', label: 'VPN', description: '一句话改分流规则、增强文件修改' },
        { tab: 'host', sub: 'overview', label: '主机', description: '系统状态智能诊断' },
        { tab: 'memo', sub: 'words', label: '备忘录', description: '单词释义、搭配与例句补全' },
      ].filter(({ tab }) => this.moduleOn(tab) && (tab !== 'host' || this.moduleOn('ai')));
    },

    async openQuickAICapability(cap) {
      if (await this.openTab(cap.tab, cap.sub)) this.closeQuickAI();
    },

    async toggleQuickAI() {
      if (this.quickAIOpen) return this.closeQuickAI();
      this.quickAIOpen = true;
      this.closeAITraceDetail();
      this.quickAIActiveID = this.activeProviderID;
      await Promise.allSettled([
        this.providersStatus === 'loaded' || this.loadAIProviders(),
        this.loadAITraces(),
      ]);
    },

    closeQuickAI() {
      this.quickAIOpen = false;
      if (this.quickAITraceID) this.closeAITraceDetail();
    },

    async switchQuickAIProvider() {
      if (this.providerWriteBlocked || !this.quickAIActiveID || this.quickAIActiveID === this.activeProviderID ||
          !this.aiProviders.some(p => p.id === this.quickAIActiveID)) return;
      this.providerSaving = true;
      try {
        await this.persistProviders(this.aiProviders, this.quickAIActiveID);
        const p = this.activeProvider;
        this.showSuccess(`已切换到 ${p ? (p.name || p.model) : this.quickAIActiveID}`);
      } catch (e) {
        this.showError(`切换失败: ${e}`);
        this.quickAIActiveID = this.activeProviderID;
      } finally { this.providerSaving = false; }
    },

    // ── Lifecycle ──────────────────────────────────────────────────────

    aiPageTitles: {
      overview: '概览', leaderboards: '模型榜单', connect: '模型连接', tools: '编码助手',
      skills: 'Skills', mcp: 'MCP', hooks: 'Hooks', docs: '文档快链', prompts: '提示词',
    },
    aiGuideOpen: null,

    get aiStatusText() {
      return this.aiReady ? '已就绪' : this.aiForm.enabled ? '待配置' : '未开启';
    },

    get aiStatusClass() {
      return this.aiReady ? 'is-ready' : this.aiForm.enabled ? 'is-pending' : '';
    },

    get promptsDirty() {
      return !!this.promptSnapshot && JSON.stringify(this.promptTemplates) !== this.promptSnapshot;
    },

    get providerDirty() {
      return !!this.providerForm && JSON.stringify(this.providerForm) !== this.providerSnapshot;
    },

    get aiWriting() {
      return this.promptSaving || this.skillEditSaving || this.hookSaving || this.providerSaving ||
        this.assistantSaving || this.aiRetainDaysSaving || this.docLinksSaving || this.mcpAdd?.applying;
    },

    get aiDraftBusy() {
      return this.skillEditLoading || this.skillAIBusy || this.hookAIBusy || this.hookSuggestBusy || this.mcpAdd?.previewing;
    },

    aiDrafts() {
      return [
        [this.promptsDirty, '提示词', () => { this.promptTemplates = JSON.parse(this.promptSnapshot); }],
        [this.skillEditDirty, 'Skill', () => this.resetSkillEditor()],
        [this.hookEditDirty, 'Hook', () => this.resetHookEditor()],
        [this.docLinkDirty, '新增文档快链', () => { this.docLinkForm = JSON.parse(this.docLinkSnapshot); }],
        [this.editingDocLinkDirty, '编辑文档快链', () => this.cancelEditDocLink()],
        [this.providerDirty, '模型服务', () => this.resetProviderEditor()],
        [this.mcpAddDirty, 'MCP', () => { this.mcpAdd = null; }],
        ...this.assistantDrafts.map(draft => [true, draft.label, draft.discard]),
      ].filter(([dirty]) => dirty);
    },

    async aiCanLeave() {
      if (this.aiWriting) {
        this.showError('正在保存中，请稍候');
        return false;
      }
      if (this.aiDraftBusy) return false;
      const drafts = this.aiDrafts();
      if (drafts.length && !(await this.confirmDiscard(drafts.map(([, label]) => label).join('、')))) return false;
      drafts.forEach(([, , discard]) => discard());
      this.mcpAdd = null;
      this.hookTemplateGalleryOpen = false;
      return true;
    },

    async openAITraceLog() {
      if (!(await this.aiGo('connect'))) return;
      this.aiTraceCollapsed = false;
      this.loadAITraces({ storage: true });
      this.focusAITraceLog();
    },

    focusAITraceLog() {
      this.$nextTick(() => this.$refs.aiTraceTitle?.focus());
    },

    // All AI navigation uses this entry point to load its subpage.
    async aiGo(sub, { checked = false } = {}) {
      if (sub === 'data') return this.openTab('settings', 'data');
      if (!checked && !(await this.canLeaveCurrentView({ targetTab: 'ai', targetSub: sub }))) return false;
      if (sub !== this.aiSubTab) {
        this.closeAITraceDetail();
        this.scrollPageTop();
      }
      this.aiSubTab = sub;
      const loaders = {
        leaderboards: () => this.loadLeaderboards(),
        overview: () => this.loadOverview(),
        connect: () => Promise.all([this.loadAIProviders(), this.loadAITraces({ storage: !this.aiTraceCollapsed })]),
        tools: () => this.loadAIUsageStatuses(),
        skills: () => this.loadSkills(),
        mcp: () => this.loadMCP(),
        hooks: () => this.loadHooks(),
        docs: () => this.loadDocLinks(),
        prompts: () => this.loadPromptTemplates(),
      };
      if (sub !== 'prompts' || !this.promptsDirty) loaders[sub]?.();
      return true;
    },

    // Hero stat cards (Skills / MCP / Hooks) are visible on every AI sub-page.
    async loadAIHeroStats() {
      await Promise.allSettled([
        this.loadSkills(),
        this.aiSubTab === 'hooks' ? this.loadHooks() : this.loadHooksStats(),
        this.mcpInventory || this.loadMCP(),
      ]);
    },

    async saveAIConfig() {
      if (this.backupBusy || this.providerSaving || this.aiSaving || this.aiRetainDaysSaving) return;
      const enabled = !!this.aiForm.enabled;
      providerRevision++;
      if (this.aiProvidersLoading) this.providersStatus = 'idle';
      this.aiProvidersLoading = false;
      this.aiSaving = true;
      this.aiTestResult = '';
      try {
        await SetAIEnabled(enabled);
        this.aiForm.enabled = enabled;
        this.showSuccess('AI 配置已保存');
      } catch (e) {
        this.aiForm.enabled = !enabled;
        await this.loadAIProviders({ afterWrite: true });
        this.showError(`保存 AI 配置失败: ${e}`);
      } finally {
        this.aiSaving = false;
      }
    },

    async testAIConfig() {
      this.aiTesting = true;
      this.aiTestResult = '';
      try {
        const result = await TestAIConfig({
          enabled: true,
          baseUrl: (this.aiForm.baseUrl || '').trim(),
          apiKey: (this.aiForm.apiKey || '').trim(),
          model: (this.aiForm.model || '').trim(),
        });
        this.aiTestResult = `连接成功：${result}`;
        this.showSuccess(`✓ 连接成功：${result}`);
      } catch (e) {
        this.showError(`AI 连接失败: ${e}`);
      } finally {
        this.aiTesting = false;
      }
    },

    // v1.2: Prompt templates.
    async generatePrompt() {
      const description = this.promptDescription.trim();
      if (!description || this.promptGenerating) return;
      this.promptGenerating = true;
      this.promptGenerationError = '';
      try {
        const result = await GeneratePrompt(description);
        this.generatedPrompt = result;
        this.promptSource = description;
      } catch (e) {
        this.promptGenerationError = String(e);
      } finally {
        this.promptGenerating = false;
      }
    },

    async loadPromptTemplates() {
      if (this.promptLoading) return;
      this.promptLoading = true;
      try {
        this.promptDefaults = (await GetDefaultPrompts()) || {};
        const current = (await GetPromptTemplates()) || {};
        const next = { ...current };
        for (const op of this.promptOps) {
          next[op.key] = current[op.key] || '';
        }
        if (!this.promptsDirty) {
          this.promptTemplates = next;
          this.promptSnapshot = JSON.stringify(next);
        }
      } catch (e) {
        this.showError(`加载 Prompt 模板失败: ${e}`);
      } finally { this.promptLoading = false; }
    },
    togglePromptDefault(key) {
      this.promptDefaultsOpen = { ...this.promptDefaultsOpen, [key]: !this.promptDefaultsOpen[key] };
    },
    useDefaultAsTemplate(key) {
      if (!this.promptSnapshot) return;
      this.promptTemplates = { ...this.promptTemplates, [key]: this.promptDefaults[key] || '' };
    },
    async savePromptTemplates() {
      if (!this.promptSnapshot || this.promptSaving || this.promptLoading) return;
      const snapshot = JSON.stringify(this.promptTemplates);
      this.promptSaving = true;
      try {
        const payload = {};
        for (const [key, value] of Object.entries(this.promptTemplates)) {
          if (value?.trim()) payload[key] = value.trim();
        }
        await SavePromptTemplates(payload);
        this.promptSnapshot = snapshot;
        this.showSuccess('Prompt 模板已保存（立即对后续 AI 调用生效）');
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.promptSaving = false;
      }
    },
    async resetPromptTemplate() {
      if (!this.promptSnapshot || this.promptSaving || this.promptLoading) return;
      if (!(await this.askConfirm('确认清空所有自定义 Prompt 模板，恢复内置默认？', { title: '恢复默认 Prompt', confirmText: '清空并恢复' }))) return;
      const blank = {};
      for (const op of this.promptOps) blank[op.key] = '';
      this.promptTemplates = blank;
      await this.savePromptTemplates();
    },

    // ── AI providers ──────────────────────────────────────────────────
    get aiProviderRevision() { return providerRevision; },

    get providerWriteBlocked() {
      return this.providersStatus !== 'loaded' || !!(this.backupBusy || this.providerSaving || this.aiSaving);
    },

    invalidateAIProviders() {
      providerRevision++;
      this.resetProviderEditor();
      this.aiProvidersLoading = false;
      this.providersStatus = 'idle';
      this.providersLoadError = '';
      this.aiProviders = [];
      this.activeProviderID = '';
      this.quickAIActiveID = '';
      this.aiForm.enabled = false;
      this.syncProviderFields();
    },

    syncProviderFields() {
      const { baseUrl = '', apiKey = '', model = '' } = this.activeProvider || {};
      Object.assign(this.aiForm, { baseUrl, apiKey, model });
    },

    async loadAIProviders({ afterWrite = false } = {}) {
      if (!afterWrite && (this.aiProvidersLoading || this.backupBusy || this.providerSaving || this.aiSaving)) return;
      const revision = ++providerRevision;
      this.aiProvidersLoading = true;
      this.providersStatus = 'loading';
      this.providersLoadError = '';
      try {
        const r = await GetAIProviders();
        if (revision !== providerRevision || this.rootDestroyed) return;
        if (!Array.isArray(r?.providers)) throw Error('模型服务列表格式无效');
        this.aiProviders = r.providers;
        this.providersStatus = 'loaded';
        this.activeProviderID = r.activeProviderId || '';
        this.quickAIActiveID = this.activeProviderID;
        this.aiForm.enabled = r.aiEnabled;
        this.syncProviderFields();
      } catch (e) {
        if (revision !== providerRevision || this.rootDestroyed) return;
        this.providersStatus = 'error';
        this.providersLoadError = String(e);
        if (afterWrite) this.showWarning(`刷新 AI 状态失败：${e}`);
      } finally {
        if (revision === providerRevision) this.aiProvidersLoading = false;
      }
    },

    async persistProviders(providers, id) {
      if (this.providersStatus !== 'loaded') throw Error('请先重新读取模型服务');
      if (this.backupBusy) throw Error('备份或恢复期间无法更改模型服务');
      providerRevision++;
      this.aiProvidersLoading = false;
      await SaveAIProviders(providers, id);
      // Drop deleted credentials even if the follow-up read fails.
      this.aiProviders = providers;
      this.activeProviderID = id;
      this.quickAIActiveID = id;
      this.syncProviderFields();
      await this.loadAIProviders({ afterWrite: true });
    },

    async openProviderEditor(provider) {
      if (!provider && this.providerWriteBlocked) return false;
      if (!(await this.closeProviderEditor())) return false;
      if (provider) {
        this.providerForm = { ...provider, _isNew: false };
      } else {
        this.providerForm = { id: '', name: '', baseUrl: '', apiKey: '', model: '', _isNew: true };
      }
      this.providerSnapshot = JSON.stringify(this.providerForm);
      return true;
    },

    async closeProviderEditor() {
      if (this.providerSaving || this.providerTesting) return false;
      if (this.providerDirty && !(await this.confirmDiscard('模型服务草稿'))) return false;
      this.resetProviderEditor();
      return true;
    },

    resetProviderEditor() {
      this.providerForm = null;
      this.providerSnapshot = '';
      this.providerTestResult = '';
    },

    async fillProviderPreset(preset) {
      if (this.providerSaving || this.providerTesting) return;
      const presets = {
        deepseek: { name: 'DeepSeek',  baseUrl: 'https://api.deepseek.com/v1',               model: 'deepseek-chat' },
        glm:      { name: 'GLM',       baseUrl: 'https://open.bigmodel.cn/api/paas/v4',       model: 'glm-4-plus' },
        openai:   { name: 'OpenAI',    baseUrl: 'https://api.openai.com/v1',                  model: 'gpt-4o-mini' },
        claude:   { name: 'Claude',    baseUrl: 'https://api.anthropic.com/v1',               model: 'claude-opus-5-5' },
        kimi:     { name: 'Kimi',      baseUrl: 'https://api.moonshot.cn/v1',                 model: 'moonshot-v1-8k' },
        qwen:     { name: 'Qwen',      baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus' },
      };
      const p = presets[preset];
      if (!p) return;
      if (this.providerForm && (!this.providerForm._isNew || this.providerDirty)) {
        if (!(await this.askConfirm('预设将填写名称、URL 和模型。切换 URL 时会清空密钥。', {
          title: '填入模型服务预设？', confirmText: '填入预设', danger: false,
        }))) return;
      }
      if (!this.providerForm && !(await this.openProviderEditor(null))) return;
      const key = this.providerForm.baseUrl === p.baseUrl ? this.providerForm.apiKey : '';
      Object.assign(this.providerForm, p, { apiKey: key });
      this.providerTestResult = '';
    },

    async saveProviderForm() {
      if (!this.providerForm || this.providerTesting) return;
      if (this.providersStatus === 'idle') await this.loadAIProviders();
      if (!this.providerForm || this.providerWriteBlocked || this.providerTesting) return;
      const f = this.providerForm;
      if (![f.name, f.baseUrl, f.apiKey, f.model].every(value => value?.trim())) {
        this.showError('请填写名称、URL、Key 和模型名');
        return;
      }
      const provider = {
        id:      f.id || `p-${Date.now()}`,
        name:    f.name.trim(),
        baseUrl: f.baseUrl.trim(),
        apiKey:  f.apiKey.trim(),
        model:   f.model.trim(),
      };
      const existing = this.aiProviders.findIndex(p => p.id === provider.id);
      let updated;
      if (existing >= 0) {
        updated = this.aiProviders.map((p, i) => i === existing ? provider : p);
      } else {
        updated = [...this.aiProviders, provider];
      }
      const activeID = this.aiProviders.some(p => p.id === this.activeProviderID) ? this.activeProviderID : provider.id;
      const previouslyEnabled = this.aiForm.enabled;
      this.providerSaving = true;
      try {
        await this.persistProviders(updated, activeID);
        const enabled = !previouslyEnabled && this.aiForm.enabled;
        this.resetProviderEditor();
        this.showSuccess(`模型服务「${provider.name}」已保存${enabled ? '并启用' : ''}`);
      } catch (e) { this.showError(`保存失败: ${e}`); }
      finally { this.providerSaving = false; }
    },

    async setActiveProvider(id) {
      if (this.providerWriteBlocked || !this.aiProviders.some(p => p.id === id)) return;
      this.providerSaving = true;
      try {
        await this.persistProviders(this.aiProviders, id);
        const p = this.aiProviders.find(p => p.id === id);
        this.showSuccess(`已切换到「${p?.name || id}」`);
      } catch (e) { this.showError(`切换失败: ${e}`); }
      finally { this.providerSaving = false; }
    },

    async deleteProvider(id) {
      if (this.providerWriteBlocked) return;
      const p = this.aiProviders.find(p => p.id === id);
      if (!p || !(await this.askConfirm(`删除 AI 模型服务「${p.name || id}」？其 API Key 也会一并删除。`)) ||
          this.providerWriteBlocked || !this.aiProviders.includes(p)) return;
      const updated = this.aiProviders.filter(p => p.id !== id);
      const newActive = this.activeProviderID === id
        ? (updated[0]?.id || '')
        : this.activeProviderID;
      this.providerSaving = true;
      try {
        await this.persistProviders(updated, newActive);
        if (this.providerForm?.id === id) this.resetProviderEditor();
        this.showSuccess(`已删除「${p?.name || id}」`);
      } catch (e) { this.showError(`删除失败: ${e}`); }
      finally { this.providerSaving = false; }
    },

    async testProviderForm() {
      if (!this.providerForm || this.providerTesting || this.providerSaving) return;
      const f = this.providerForm;
      this.providerTesting = true;
      this.providerTestResult = '';
      try {
        const result = await TestAIConfig({
          enabled: true,
          baseUrl: f.baseUrl.trim(),
          apiKey:  f.apiKey.trim(),
          model:   f.model.trim(),
        });
        if (this.providerForm === f) this.providerTestResult = `✓ ${result}`;
      } catch (e) {
        if (this.providerForm === f) this.providerTestResult = `✗ ${e}`;
      } finally {
        this.providerTesting = false;
      }
    },

    // ── AI trace log ──────────────────────────────────────────────────
    loadAITraces({ storage = false } = {}) {
      if (storage) this.loadTraceStorage();
      return this.loadAITracePage('');
    },

    loadAITracePage(cursor) {
      if (this.rootDestroyed) return;
      if (cursor) return this.readAITracePage(cursor);
      if (firstPageLoad) return firstPageLoad;
      const version = ++pageVersion;
      traceReads.invalidatePrefix('page:');
      pageLoads = 0;
      firstPageLoad = this.readAITracePage('').finally(() => {
        if (version === pageVersion) firstPageLoad = undefined;
      });
      return firstPageLoad;
    },

    async readAITracePage(cursor) {
      const version = pageVersion;
      this.aiTracePageBusy = ++pageLoads > 0;
      this.aiTracePageError = '';
      try {
        const page = await traceReads.load('page:' + cursor, () => GetAITraceSummaries(50, cursor));
        if (version !== pageVersion || !page) return;
        const incoming = page.items || [];
        const byEvent = new Map(incoming.map(trace => [persistedTraceKey(trace), trace.id]));
        const existing = cursor ? this.aiTraces.filter(trace => !byEvent.has(trace.eventKey)) : [];
        const seen = new Set();
        const rows = [...existing, ...incoming].filter(trace => {
          if (seen.has(trace.id)) return false;
          seen.add(trace.id);
          return true;
        });
        for (const trace of this.aiTraces) {
          if (seen.has(trace.id)) continue;
          traceCache.delete(trace.id);
          traceReads.invalidate('detail:' + trace.id);
          const persistedID = byEvent.get(trace.eventKey);
          if (this.aiTraceID === trace.id || this.quickAITraceID === trace.id) {
            if (!persistedID) this.closeAITraceDetail();
            else if (this.aiTraceID === trace.id) this.aiTraceID = persistedID;
            else this.quickAITraceID = persistedID;
          }
        }
        this.aiTraces = rows;
        this.aiTraceCursor = page.hasMore ? page.nextCursor : '';
      } catch (error) {
        if (version === pageVersion) {
          this.aiTracePageError = `加载调用日志失败：${error}`;
          this.aiTraceFailedCursor = cursor;
        }
      } finally {
        if (version === pageVersion) this.aiTracePageBusy = --pageLoads > 0;
      }
    },

    loadMoreAITraces() {
      if (this.aiTracePageBusy) return;
      if (this.aiTracePageError) return this.loadAITracePage(this.aiTraceFailedCursor);
      if (this.aiTraceCursor) return this.loadAITracePage(this.aiTraceCursor);
    },

    mergeLiveTrace(trace) {
      const eventKey = liveTraceKey(trace);
      const matched = this.aiTraces.find(row => row.eventKey === eventKey ||
        (!row.eventKey && persistedTraceKey(row) === eventKey));
      const id = matched?.id || (String(trace.id).startsWith('live:') ? trace.id : 'live:' + trace.id);
      const { at, op, model, durationMs } = trace;
      const summary = { id, at, op, model, durationMs, failed: trace.failed ?? !!trace.error };
      if (!matched || matched.eventKey) summary.eventKey = eventKey;
      this.aiTraces = [summary, ...this.aiTraces.filter(row => row.id !== id)];
    },

    invalidateTraceStorage() {
      storageRequest++;
      traceReads.invalidate('storage');
    },

    async loadTraceStorage() {
      const revision = this.retentionRevision;
      const request = ++storageRequest;
      try {
        const info = await traceReads.load('storage', GetAITraceStorageInfo);
        if (info !== undefined && request === storageRequest && revision === this.retentionRevision && !this.rootDestroyed) {
          this.aiTraceStorage = info;
          if (!this.retentionSaving && !this.aiRetainDaysSaving) syncTraceRetention(this, info?.retainDays);
        }
      } catch (_) {}
    },

    clearAITraceState() {
      pageVersion++;
      traceReads.clear();
      traceCache.clear();
      this.closeAITraceDetail();
      this.aiTraces = [];
      this.aiTraceCursor = '';
      this.aiTracePageBusy = false;
      this.aiTracePageError = '';
      this.aiTraceFailedCursor = '';
      this.aiTraceStorage = null;
      firstPageLoad = undefined;
      pageLoads = 0;
    },

    async clearAITracesLog() {
      if (!(await this.askConfirm('清空全部 AI 调用日志？此操作不可撤销。', { title: '确认清空', confirmText: '清空' }))) return;
      try {
        await CleanupDataDir('traces');
        this.clearAITraceState();
        await this.loadTraceStorage();
        this.showSuccess('调用日志已清空');
      } catch (e) { this.showError(`清空调用日志失败：${e}`); }
    },

    async saveRetainDays(days) {
      if (this.backupBusy || this.dataInventoryLoading || this.retentionSaving || this.aiRetainDaysSaving || this.aiSaving) return;
      const d = Number(days);
      if (!Number.isSafeInteger(d) || d < 1) return;
      this.aiRetainDaysSaving = true;
      try {
        const before = this.traceRetainBaseline ?? (this.retentionSnapshot && JSON.parse(this.retentionSnapshot).traceRetainDays);
        if (!Number.isSafeInteger(before) || before < 1) {
          this.showError('尚未取得日志保留时间，请刷新后再试');
          return;
        }
        if (d < before && !(await this.askConfirm(
          `AI 调用日志 ${before} 天 → ${d} 天。下次清理时将永久删除超期日志。`,
          { title: '缩短日志保留时间？', confirmText: '保存策略' },
        ))) return;
        await SaveAITraceRetainDays(d);
        invalidateRetentionReads(this);
        syncTraceRetention(this, d);
        await this.loadTraceStorage();
        this.showSuccess(`日志保留 ${d} 天`);
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.aiRetainDaysSaving = false;
      }
    },

    closeAITraceDetail() {
      detailVersion++;
      this.aiTraceID = null;
      this.quickAITraceID = null;
      this.aiTraceDetail = null;
      this.aiTraceDetailBusy = false;
      this.aiTraceDetailError = '';
    },

    async toggleAITrace(id, quick = false) {
      const wasOpen = (quick ? this.quickAITraceID : this.aiTraceID) === id;
      this.closeAITraceDetail();
      const row = this.aiTraces.find(trace => trace.id === id);
      if (wasOpen || !row) return;
      const version = detailVersion;
      const target = quick ? 'quickAITraceID' : 'aiTraceID';
      this[target] = id;
      this.aiTraceDetailBusy = true;
      try {
        const cached = traceCache.get(id);
        let detail = cached ? JSON.parse(cached) : null;
        if (!detail) {
          detail = await traceReads.load('detail:' + id, async () => {
            const entry = await GetAITraceDetail(id);
            return entry ? JSON.stringify(entry) : null;
          });
          if (version !== detailVersion) return;
          if (detail) {
            traceCache.set(id, detail);
            detail = JSON.parse(detail);
          }
        }
        if (version !== detailVersion) return;
        this.aiTraceDetail = detail;
        if (!detail) this.aiTraceDetailError = '调用详情不可用';
      } catch (error) {
        if (version === detailVersion) this.aiTraceDetailError = `读取调用详情失败：${error}`;
      } finally {
        if (version === detailVersion) this.aiTraceDetailBusy = false;
      }
    },

    async openRecentTraceError(trace) {
      if (!(await this.aiGo('connect'))) return;
      this.aiTraceCollapsed = false;
      this.loadTraceStorage();
      this.focusAITraceLog();
      return this.toggleAITrace(trace.id);
    },

    formatBytes(b) {
      if (b < 1024) return b + ' B';
      if (b < 1024 * 1024) return (b / 1024).toFixed(1) + ' KB';
      return (b / 1024 / 1024).toFixed(1) + ' MB';
    },

    async loadOverview() {
      await Promise.allSettled([
        this.loadAIUsageStatuses(), this.loadAIProviders(), this.loadMCP(),
        this.loadDocLinks(), this.loadAITraces(),
      ]);
    },

    async duplicateProvider(p) {
      if (!(await this.openProviderEditor(null))) return;
      // Cloning is for "same endpoint + key, different model", so the key comes along.
      this.providerForm = { id: '', name: `${p.name || p.model || '模型服务'} 副本`, baseUrl: p.baseUrl || '', model: p.model || '', apiKey: p.apiKey || '', _isNew: true };
      this.providerTestResult = '';
    },

    get recentTraceErrors() {
      return (this.aiTraces || []).filter(t => t.failed).slice(0, 3);
    },
  };
}
