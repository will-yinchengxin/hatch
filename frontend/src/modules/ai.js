import {
  ClearAITraces,
  GeneratePrompt,
  GetAIProviders,
  GetAITraceStorageInfo,
  GetAITraces,
  GetDefaultPrompts,
  GetHooksStats,
  GetPromptTemplates,
  GetSkillsStats,
  SaveAIConfig,
  SaveAIProviders,
  SavePromptTemplates,
  TestAIConfig,
} from '../api.js';

export function aiState() {
  return {
    aiForm: { enabled: false, baseUrl: '', apiKey: '', model: '' },
    aiSaving: false,
    aiTesting: false,
    aiTestResult: '',

    // Multi-provider state
    aiProviders: [],
    aiProvidersLoading: false,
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
    aiTraceExpanded: {},
    aiTraceStorage: null,
    aiRetainDaysSaving: false,
    aiTraceCollapsed: true,

    // AI sub-navigation
    aiSubTab: 'overview',    // 'overview' | 'connect' | 'tools' | 'skills' | 'mcp' | 'hooks' | 'docs' | 'prompts' | 'data'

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
      const p = this.activeProvider;
      if (!p) return '';
      const label = p.name || '未命名';
      return p.model ? `✦ ${label} · ${p.model}` : `✦ ${label}`;
    },

    async toggleQuickAI() {
      this.quickAIOpen = !this.quickAIOpen;
      if (this.quickAIOpen) {
        this.quickAIActiveID = this.activeProviderID;
        // refresh providers + traces lazily
        try { if (!this.aiProviders.length) await this.loadAIProviders(); } catch (_) {}
        try { await this.loadAITraces(); } catch (_) {}
      }
    },

    async switchQuickAIProvider() {
      if (this.providerSaving || !this.quickAIActiveID || this.quickAIActiveID === this.activeProviderID) return;
      this.providerSaving = true;
      try {
        await SaveAIProviders(this.aiProviders, this.quickAIActiveID);
        this.activeProviderID = this.quickAIActiveID;
        const p = this.activeProvider;
        // Keep legacy aiForm in sync so the connect page reflects switch
        if (p && this.aiForm) {
          this.aiForm.baseUrl = p.baseUrl;
          this.aiForm.apiKey  = p.apiKey;
          this.aiForm.model   = p.model;
        }
        this.showSuccess(`已切换到 ${p ? (p.name || p.model) : this.quickAIActiveID}`);
      } catch (e) {
        this.showError(`切换失败: ${e}`);
        this.quickAIActiveID = this.activeProviderID;
      } finally { this.providerSaving = false; }
    },

    // ── Lifecycle ──────────────────────────────────────────────────────

    aiPageTitles: {
      overview: '概览', leaderboards: '模型榜单', connect: '连接', tools: '助手',
      skills: 'Skills', mcp: 'MCP', hooks: 'Hooks', docs: '文档', prompts: '提示词', data: '数据',
    },
    aiGuideOpen: null,

    get aiStatusText() {
      return this.aiReady ? '已就绪' : this.aiForm.enabled ? '待配置' : 'OFF';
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

    async aiCanLeave() {
      if (this.promptSaving || this.skillEditSaving || this.hookSaving || this.providerSaving ||
          this.retentionSaving || this.assistantSaving || this.mcpAdd?.applying) {
        this.showError('正在保存中，请稍候');
        return false;
      }
      if (this.skillEditLoading || this.skillAIBusy || this.hookAIBusy || this.hookSuggestBusy || this.mcpAdd?.previewing) return false;
      const drafts = [
        [this.promptsDirty, '提示词', () => { this.promptTemplates = JSON.parse(this.promptSnapshot); }],
        [this.skillEditDirty, 'Skill', () => this.resetSkillEditor()],
        [this.hookEditDirty, 'Hook', () => this.resetHookEditor()],
        [this.providerDirty, '提供商', () => this.resetProviderEditor()],
        [this.retentionDirty, '保留策略', () => { this.retention = JSON.parse(this.retentionSnapshot); }],
        [this.mcpAddDirty, 'MCP', () => { this.mcpAdd = null; }],
        ...this.assistantDrafts.map(draft => [true, draft.label, draft.discard]),
      ].filter(([dirty]) => dirty);
      if (drafts.length && !(await this.confirmDiscard(drafts.map(([, label]) => label).join('、')))) return false;
      drafts.forEach(([, , discard]) => discard());
      this.mcpAdd = null;
      this.hookTemplateGalleryOpen = false;
      return true;
    },

    async openAITraceLog() {
      if (!(await this.aiGo('connect'))) return;
      this.aiTraceCollapsed = false;
      this.loadAITraces();
    },

    // All AI navigation uses this entry point to load its subpage.
    async aiGo(sub, { checked = false } = {}) {
      if (!checked && !(await this.canLeaveCurrentView({ targetTab: 'ai', targetSub: sub }))) return false;
      if (sub !== this.aiSubTab) this.scrollPageTop();
      this.aiSubTab = sub;
      const loaders = {
        leaderboards: () => this.loadLeaderboards(),
        overview: () => this.loadOverview(),
        connect: () => this.loadAIProviders(),
        tools: () => this.loadAIUsageStatuses(),
        skills: () => this.loadSkills(),
        mcp: () => this.loadMCP(),
        hooks: () => this.loadHooks(),
        docs: () => this.loadDocLinks(),
        prompts: () => this.loadPromptTemplates(),
        data: () => this.loadDataInventory(),
      };
      if (sub !== 'prompts' || !this.promptsDirty) loaders[sub]?.();
      return true;
    },

    // Hero stat cards (Skills / MCP / Hooks) are visible on every AI sub-page.
    async loadAIHeroStats() {
      try { this.skillsStats = await GetSkillsStats(); } catch (_) {}
      try { this.hooksStats = await GetHooksStats(); } catch (_) {}
      try { if (!this.mcpInventory) await this.loadMCP(); } catch (_) {}
    },

    async saveAIConfig() {
      if (this.aiSaving || this.aiRetainDaysSaving) return;
      this.aiSaving = true;
      this.aiTestResult = '';
      try {
        await SaveAIConfig({
          enabled: !!this.aiForm.enabled,
          baseUrl: (this.aiForm.baseUrl || '').trim(),
          apiKey: (this.aiForm.apiKey || '').trim(),
          model: (this.aiForm.model || '').trim(),
          traceRetainDays: this.aiForm.traceRetainDays || 3,
        });
        await this.loadConfig();
        this.showSuccess('AI 配置已保存');
      } catch (e) {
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
    async loadAIProviders() {
      if (this.aiProvidersLoading) return;
      this.aiProvidersLoading = true;
      try {
        const r = await GetAIProviders();
        this.aiProviders = r.providers || [];
        this.activeProviderID = r.activeProviderId || '';
      } catch (_) {} finally { this.aiProvidersLoading = false; }
    },

    async openProviderEditor(provider) {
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
      if (this.providerDirty && !(await this.confirmDiscard('提供商草稿'))) return false;
      this.resetProviderEditor();
      return true;
    },

    resetProviderEditor() {
      this.providerForm = null;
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
          title: '填入提供商预设？', confirmText: '填入预设', danger: false,
        }))) return;
      }
      if (!this.providerForm && !(await this.openProviderEditor(null))) return;
      const key = this.providerForm.baseUrl === p.baseUrl ? this.providerForm.apiKey : '';
      Object.assign(this.providerForm, p, { apiKey: key });
      this.providerTestResult = '';
    },

    async saveProviderForm() {
      if (!this.providerForm || this.providerSaving || this.providerTesting) return;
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
      const activeID = this.activeProviderID || provider.id;
      this.providerSaving = true;
      try {
        await SaveAIProviders(updated, activeID);
        this.aiProviders = updated;
        this.activeProviderID = activeID;
        this.resetProviderEditor();
        this.showSuccess(`提供商「${provider.name}」已保存`);
      } catch (e) { this.showError(`保存失败: ${e}`); }
      finally { this.providerSaving = false; }
    },

    async setActiveProvider(id) {
      if (this.providerSaving) return;
      this.providerSaving = true;
      try {
        await SaveAIProviders(this.aiProviders, id);
        this.activeProviderID = id;
        const p = this.aiProviders.find(p => p.id === id);
        this.showSuccess(`已切换到「${p?.name || id}」`);
      } catch (e) { this.showError(`切换失败: ${e}`); }
      finally { this.providerSaving = false; }
    },

    async deleteProvider(id) {
      if (this.providerSaving) return;
      const p = this.aiProviders.find(p => p.id === id);
      if (!(await this.askConfirm(`删除 AI 提供商「${p?.name || id}」？其 API Key 也会一并删除。`)) || this.providerSaving) return;
      const updated = this.aiProviders.filter(p => p.id !== id);
      const newActive = this.activeProviderID === id
        ? (updated[0]?.id || '')
        : this.activeProviderID;
      this.providerSaving = true;
      try {
        await SaveAIProviders(updated, newActive);
        this.aiProviders = updated;
        this.activeProviderID = newActive;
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
    async loadAITraces() {
      try {
        this.aiTraces = await GetAITraces() || [];
      } catch (_) {}
      await this.loadTraceStorage();
    },

    async loadTraceStorage() {
      try {
        this.aiTraceStorage = await GetAITraceStorageInfo();
      } catch (_) {}
    },

    async clearAITracesLog() {
      if (!(await this.askConfirm('清空全部 AI 调用日志？此操作不可撤销。', { title: '确认清空', confirmText: '清空' }))) return;
      try {
        await ClearAITraces();
        this.aiTraces = [];
        this.aiTraceExpanded = {};
        this.aiTraceStorage = null;
        await this.loadTraceStorage();
        this.showSuccess('调用日志已清空');
      } catch (_) {}
    },

    async saveRetainDays(days) {
      if (this.aiRetainDaysSaving || this.aiSaving) return;
      const d = parseInt(days, 10);
      if (!d || d < 1) return;
      this.aiRetainDaysSaving = true;
      try {
        await SaveAIConfig({ ...this.aiForm, traceRetainDays: d });
        this.aiForm.traceRetainDays = d;
        await this.loadTraceStorage();
        this.showSuccess(`日志保留 ${d} 天`);
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.aiRetainDaysSaving = false;
      }
    },

    toggleAITrace(id) {
      this.aiTraceExpanded = { ...this.aiTraceExpanded, [id]: !this.aiTraceExpanded[id] };
    },

    formatBytes(b) {
      if (b < 1024) return b + ' B';
      if (b < 1024 * 1024) return (b / 1024).toFixed(1) + ' KB';
      return (b / 1024 / 1024).toFixed(1) + ' MB';
    },

    async loadOverview() {
      try { await this.loadAIUsageStatuses(); } catch (_) {}
      try { if (!this.aiProviders.length) await this.loadAIProviders(); } catch (_) {}
      try { this.skillsStats = await GetSkillsStats(); } catch (_) {}
      try { await this.loadMCP(); } catch (_) {}
      try { this.hooksStats = await GetHooksStats(); } catch (_) {}
      try { if (!this.docLinks.length) await this.loadDocLinks(); } catch (_) {}
      try { if (!this.aiTraces.length) await this.loadAITraces(); } catch (_) {}
    },

    async duplicateProvider(p) {
      if (!(await this.openProviderEditor(null))) return;
      // Cloning is for "same endpoint + key, different model", so the key comes along.
      this.providerForm = { id: '', name: `${p.name || p.model || '提供商'} 副本`, baseUrl: p.baseUrl || '', model: p.model || '', apiKey: p.apiKey || '', _isNew: true };
      this.providerTestResult = '';
    },

    get recentTraceErrors() {
      return (this.aiTraces || []).filter(t => t.error).slice(0, 3);
    },
  };
}
