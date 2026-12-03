import {
  DeleteClaudeCodePreset,
  DeleteCodexPreset,
  GetAntigravityConfig,
  GetAntigravityStatus,
  GetAntigravityUsage,
  GetClaudeCodeConfig,
  GetClaudeCodePresets,
  GetClaudeCodeStatus,
  GetClaudeSettings,
  GetCodexConfig,
  GetCodexModelConfig,
  GetCodexPresets,
  GetCodexUsageStatus,
  InstallAssistantCLI,
  ListAntigravityModels,
  RefreshClaudeUsage,
  SaveAntigravityConfig,
  SaveClaudeCodePreset,
  SaveClaudeSettings,
  SaveCodexConfig,
  SaveCodexPreset,
  SetAntigravityModel,
  SetClaudeCodeConfig,
  SetCodexModelConfig,
} from '../api.js';

export function assistantsState() {
  return {
    // Claude Code status
    claudeStatus: null,
    claudeStatusLoading: false,

    // Codex usage status
    codexStatus: null,
    codexStatusLoading: false,
    antigravityStatus: null,
    antigravityStatusLoading: false,
    antigravityUsage: [],
    antigravityUsageLoading: false,
    antigravityUsageError: '',
    antigravityConfig: null,
    antigravityConfigBusy: false,
    antigravityConfigError: '',
    antigravityEditorOpen: false,
    antigravitySettingsText: '',
    antigravityModelChoice: '',
    antigravityCustomModel: '',
    // Example labels from Google's documented `agy models` output.
    antigravityModels: [
      'Gemini 4 Neon (Medium)', 'Gemini 4 Neon (XHigh)', 'Gemini 4 Carbon (Medium)',
      'Gemini 4 Carbon (High)', 'Gemini 4 Hydrogen (Medium)', 'Gemini 4 Hydrogen (Low)',
      'Gemini 3.7 Flash (Medium)', 'Gemini 3.1 Pro (High)',
    ],
    antigravityRecommended: [
      { name: '极速', label: '4 Hydrogen', effort: 'low', model: 'Gemini 4 Hydrogen (Low)' },
      { name: '均衡', label: '4 Hydrogen', effort: 'medium', model: 'Gemini 4 Hydrogen (Medium)' },
      { name: '精深', label: '4 Carbon', effort: 'high', model: 'Gemini 4 Carbon (High)' },
      { name: '攻坚', label: '4 Neon', effort: 'xhigh', model: 'Gemini 4 Neon (XHigh)' },
    ],
    antigravityModelsLoading: false,
    antigravityModelsError: '',
    assistantCLIInstalling: '',
    assistantCLIInstallErrors: {},

    // Claude Code model + effort config.
    // Claude Code catalog and persistent effort levels, checked 2026-12.
    claudeModels: [
      { value: 'opus',              label: 'Opus（最新 · 5.5）',          kind: 'alias',  efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'sonnet',            label: 'Sonnet（最新 · 5.5）',        kind: 'alias',  efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'fable',             label: 'Fable（最新 · 5.2）',         kind: 'alias',  efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'haiku',             label: 'Haiku（最新 · 5.5）',         kind: 'alias',  efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'best',              label: 'Best（同 Opus）', kind: 'alias',  efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'opusplan',          label: '规划用 Opus，执行用 Sonnet',  kind: 'alias',  efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-fable-5-2',  label: 'Fable 5.2',      kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-fable-5-1',  label: 'Fable 5.1',      kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-opus-5-5',   label: 'Opus 5.5',       kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-sonnet-5-5', label: 'Sonnet 5.5',     kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-haiku-5-5',  label: 'Haiku 5.5',      kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-fable-5',    label: 'Fable 5',        kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-opus-5',     label: 'Opus 5',         kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-sonnet-5',   label: 'Sonnet 5',       kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-opus-4-8',   label: 'Opus 4.8',       kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-opus-4-7',   label: 'Opus 4.7',       kind: 'pinned', efforts: ['low', 'medium', 'high', 'xhigh'] },
      { value: 'claude-opus-4-6',   label: 'Opus 4.6',       kind: 'pinned', efforts: ['low', 'medium', 'high'] },
      { value: 'claude-sonnet-4-6', label: 'Sonnet 4.6',     kind: 'pinned', efforts: ['low', 'medium', 'high'] },
      { value: 'claude-haiku-4-5',  label: 'Haiku 4.5',      kind: 'pinned', efforts: [] },
    ],
    claudeCodeConfig: { model: '', effortLevel: '' },
    claudeCodeConfigSaving: false,
    claudeCodePresets: [],
    claudeCodePresetForm: { id: '', name: '', model: '', effortLevel: '' },
    claudeCodePresetOpen: false,  // inline add/edit form visible

    // Codex model + reasoning effort + goal-mode config
    // Codex catalog and supported efforts checked against Codex CLI 0.173.0 (2026-12).
    // Account and workspace availability still applies.
    codexModels: [
      { value: 'gpt-6.2-sol',   label: 'GPT-6.2 Sol · 日常编码 / 多步任务',     kind: 'current', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-6.2-astra', label: 'GPT-6.2 Astra · 复杂端到端任务',        kind: 'current', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-6.1-terra', label: 'GPT-6.1 Terra · 视觉理解 / 电脑操作',   kind: 'current', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-6.1-sol',   label: 'GPT-6.1 Sol',                          kind: 'current', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-6-astra',   label: 'GPT-6 Astra',                          kind: 'current', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-6-sol',     label: 'GPT-6 Sol',                            kind: 'current', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-6-luna',    label: 'GPT-6 Luna · 轻快、可重复的任务',        kind: 'current', efforts: ['low', 'medium', 'high', 'xhigh', 'max'] },
      { value: 'gpt-5.6-sol',   label: 'GPT-5.6 Sol',                          kind: 'legacy', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-5.6-terra', label: 'GPT-5.6 Terra',                        kind: 'legacy', efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] },
      { value: 'gpt-5.6-luna',  label: 'GPT-5.6 Luna',                         kind: 'legacy', efforts: ['low', 'medium', 'high', 'xhigh', 'max'] },
      { value: 'gpt-5.5',       label: 'GPT-5.5 · 仅 API Key 登录可用',         kind: 'legacy', efforts: ['low', 'medium', 'high', 'xhigh'] },
    ],
    codexModelConfig: { model: '', effortLevel: '', goalsEnabled: false },
    codexModelConfigSaving: false,
    codexPresets: [],
    codexPresetForm: { id: '', name: '', model: '', effortLevel: '' },
    codexPresetOpen: false,

    // Config file editors
    claudeSettingsOpen: false,
    claudeSettingsContent: '',
    claudeSettingsSaving: false,
    codexConfigOpen: false,
    codexConfigContent: '',
    codexConfigSaving: false,

    // ── Claude Code / Codex usage status ──────────────────────────────
    // ── AI tool status ─────────────────────────────────────────────────
    async loadAIUsageStatuses() {
      const onTools = this.aiSubTab === 'tools';
      if (onTools || !this.claudeStatus) this.loadClaudeStatus();
      if (onTools || !this.codexStatus) this.loadCodexStatus();
      if (onTools || this.aiSubTab === 'overview') this.loadAntigravityStatus();
      if (onTools) {
        if (!this.antigravityConfig) this.loadAntigravityConfig();
      }
      if (!this.skills.length) this.loadSkills();
      this.loadClaudeCodeConfig();
      this.loadClaudeCodePresets();
      this.loadCodexModelConfig();
      this.loadCodexPresets();
    },

    async loadClaudeCodeConfig() {
      try {
        this.claudeCodeConfig = await GetClaudeCodeConfig();
      } catch (e) { /* silent */ }
    },

    async saveClaudeCodeConfig() {
      this.claudeCodeConfigSaving = true;
      try {
        await SetClaudeCodeConfig(
          this.claudeCodeConfig.model || '',
          this.claudeCodeConfig.effortLevel || ''
        );
        await this.loadClaudeCodeConfig();   // refresh effectiveModel (alias resolution)
        this.showSuccess('Claude Code 配置已保存');
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.claudeCodeConfigSaving = false;
      }
    },

    async loadClaudeCodePresets() {
      try {
        this.claudeCodePresets = await GetClaudeCodePresets() || [];
      } catch (e) { /* silent */ }
    },

    openNewPreset() {
      this.claudeCodePresetForm = {
        id: '',
        name: '',
        model: this.claudeCodeConfig.model || '',
        effortLevel: this.claudeCodeConfig.effortLevel || '',
      };
      this.claudeCodePresetOpen = true;
    },

    openEditPreset(preset) {
      this.claudeCodePresetForm = { ...preset };
      this.claudeCodePresetOpen = true;
    },

    async saveClaudeCodePreset() {
      if (!this.claudeCodePresetForm.name.trim()) {
        this.showError('预设名称不能为空');
        return;
      }
      try {
        await SaveClaudeCodePreset(this.claudeCodePresetForm);
        this.claudeCodePresetOpen = false;
        await this.loadClaudeCodePresets();
        this.showSuccess('预设已保存');
      } catch (e) {
        this.showError(`保存预设失败: ${e}`);
      }
    },

    async deleteClaudeCodePreset(id) {
      const preset = this.claudeCodePresets.find(p => p.id === id);
      if (!(await this.askConfirm(`删除 Claude Code 预设「${preset?.name || id}」？`))) return;
      try {
        await DeleteClaudeCodePreset(id);
        await this.loadClaudeCodePresets();
        this.showSuccess('预设已删除');
      } catch (e) {
        this.showError(`删除预设失败: ${e}`);
      }
    },

    async applyClaudeCodePreset(preset) {
      this.claudeCodeConfig = {
        ...this.claudeCodeConfig,
        model: preset.model,
        effortLevel: preset.effortLevel,
      };
      await this.saveClaudeCodeConfig();
    },

    isKnownClaudeModel(model) {
      return this.claudeModels.some(item => item.value === model);
    },

    claudeEffortOptions(model) {
      const all = ['low', 'medium', 'high', 'xhigh'];
      if (!model) return all;   // 系统默认: don't constrain until a model is chosen
      const item = this.claudeModels.find(candidate => candidate.value === model);
      return item ? item.efforts : all;
    },

    normalizeClaudeEffort(config) {
      if (!config?.effortLevel || this.claudeEffortOptions(config.model).includes(config.effortLevel)) return;
      config.effortLevel = '';
    },

    async loadCodexModelConfig() {
      try {
        this.codexModelConfig = await GetCodexModelConfig();
      } catch (e) { /* silent */ }
    },

    async saveCodexModelConfig() {
      this.codexModelConfigSaving = true;
      try {
        await SetCodexModelConfig(
          this.codexModelConfig.model || '',
          this.codexModelConfig.effortLevel || '',
          !!this.codexModelConfig.goalsEnabled
        );
        this.showSuccess('Codex 配置已保存');
        if (this.codexConfigOpen) await this.openCodexConfig();
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.codexModelConfigSaving = false;
      }
    },

    async loadCodexPresets() {
      try {
        this.codexPresets = await GetCodexPresets() || [];
      } catch (e) { /* silent */ }
    },

    openNewCodexPreset() {
      this.codexPresetForm = {
        id: '',
        name: '',
        model: this.codexModelConfig.model || '',
        effortLevel: this.codexModelConfig.effortLevel || '',
      };
      this.codexPresetOpen = true;
    },

    openEditCodexPreset(preset) {
      this.codexPresetForm = { ...preset };
      this.codexPresetOpen = true;
    },

    async saveCodexPreset() {
      if (!this.codexPresetForm.name.trim()) {
        this.showError('预设名称不能为空');
        return;
      }
      try {
        await SaveCodexPreset(this.codexPresetForm);
        this.codexPresetOpen = false;
        await this.loadCodexPresets();
        this.showSuccess('预设已保存');
      } catch (e) {
        this.showError(`保存预设失败: ${e}`);
      }
    },

    async deleteCodexPreset(id) {
      const preset = this.codexPresets.find(p => p.id === id);
      if (!(await this.askConfirm(`删除 Codex 预设「${preset?.name || id}」？`))) return;
      try {
        await DeleteCodexPreset(id);
        await this.loadCodexPresets();
        this.showSuccess('预设已删除');
      } catch (e) {
        this.showError(`删除预设失败: ${e}`);
      }
    },

    async applyCodexPreset(preset) {
      this.codexModelConfig = {
        ...this.codexModelConfig,
        model: preset.model,
        effortLevel: preset.effortLevel,
      };
      await this.saveCodexModelConfig();
    },

    isKnownCodexModel(model) {
      return this.codexModels.some(item => item.value === model);
    },

    codexEffortOptions(model) {
      const all = ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'];
      const item = this.codexModels.find(candidate => candidate.value === model);
      return item ? item.efforts : all;
    },

    normalizeCodexEffort(config) {
      if (!config?.effortLevel || this.codexEffortOptions(config.model).includes(config.effortLevel)) return;
      config.effortLevel = '';
    },

    effortLabel(level) {
      return { low: 'low', medium: 'medium', high: 'high', xhigh: 'xhigh', max: 'max', ultra: 'ultra' }[level] || '系统默认';
    },

    modelLabel(model) {
      return this.claudeModels.find(item => item.value === model)?.label || model || '默认';
    },

    codexModelLabel(model) {
      const label = this.codexModels.find(item => item.value === model)?.label;
      return label ? label.split(' · ')[0] : (model || '默认');
    },

    async loadClaudeStatus() {
      if (this.claudeStatusLoading || this.assistantCLIInstalling === 'claude') return;
      this.claudeStatusLoading = true;
      try {
        this.claudeStatus = await GetClaudeCodeStatus();
      } catch (e) {
        this.showError(`获取 Claude Code 状态失败: ${e}`);
      } finally {
        this.claudeStatusLoading = false;
      }
    },

    // ↻ on the Claude Code card: run a one-line Haiku prompt via the claude CLI so
    // the 5h/7d usage cache refreshes without opening an interactive session.
    async refreshClaudeUsage() {
      if (this.claudeStatusLoading || this.assistantCLIInstalling === 'claude') return;
      if (!this.claudeStatus?.claudeInstalled) return this.loadClaudeStatus();
      this.claudeStatusLoading = true;
      try {
        this.claudeStatus = await RefreshClaudeUsage();
        this.showSuccess('已通过 Haiku 刷新 Claude 用量');
      } catch (e) {
        this.showError(`刷新 Claude 用量失败: ${e}`);
        try { this.claudeStatus = await GetClaudeCodeStatus(); } catch {}
      } finally {
        this.claudeStatusLoading = false;
      }
    },

    async loadCodexStatus() {
      if (this.codexStatusLoading || this.assistantCLIInstalling === 'codex') return;
      this.codexStatusLoading = true;
      try {
        this.codexStatus = await GetCodexUsageStatus();
      } catch (e) {
        this.showError(`获取 Codex 状态失败: ${e}`);
      } finally {
        this.codexStatusLoading = false;
      }
    },

    async loadAntigravityStatus() {
      if (this.antigravityStatusLoading || this.assistantCLIInstalling === 'agy') return;
      this.antigravityStatusLoading = true;
      try {
        this.antigravityStatus = await GetAntigravityStatus();
        if (this.antigravityStatus.installed) this.loadAntigravityUsage();
      } catch (e) {
        this.showError(`获取 Antigravity 状态失败: ${e}`);
      } finally {
        this.antigravityStatusLoading = false;
      }
    },

    async loadAntigravityUsage() {
      if (this.antigravityUsageLoading) return;
      this.antigravityUsageLoading = true;
      this.antigravityUsageError = '';
      try {
        this.antigravityUsage = await GetAntigravityUsage() || [];
      } catch (e) {
        this.antigravityUsage = [];
        this.antigravityUsageError = String(e);
      } finally {
        this.antigravityUsageLoading = false;
      }
    },

    get antigravityOverviewUsage() {
      return ['5h', '7d'].map(label => {
        let peak = null;
        for (const group of this.antigravityUsage) {
          const quota = group.windows?.find(window => window.label === label && window.available);
          if (quota && (!peak || quota.usedPercent > peak.usedPercent)) peak = { ...quota, group: group.name };
        }
        return peak;
      }).filter(Boolean);
    },

    openAntigravityAssistant() {
      this.aiGo('tools');
      this.$nextTick(() => {
        const section = document.getElementById('antigravity-assistant');
        section?.focus({ preventScroll: true });
        section?.scrollIntoView({ block: 'nearest' });
      });
    },

    async installAssistantCLI(name) {
      if (this.assistantCLIInstalling) return;
      this.assistantCLIInstalling = name;
      this.assistantCLIInstallErrors[name] = '';
      try {
        const version = await InstallAssistantCLI(name);
        if (name === 'claude') {
          this.claudeStatus = { ...this.claudeStatus, claudeInstalled: true, claudeVersion: version };
        } else if (name === 'codex') {
          this.codexStatus = { ...this.codexStatus, codexInstalled: true, codexVersion: version };
        } else {
          this.antigravityStatus = { installed: true, version };
          this.loadAntigravityUsage();
        }
        this.showSuccess(`${name} CLI 已就绪`);
      } catch (e) {
        this.assistantCLIInstallErrors[name] = `安装失败：${e}`;
      } finally {
        this.assistantCLIInstalling = '';
      }
    },

    get antigravityModelDraft() {
      return this.antigravityModelChoice === '__custom__'
        ? this.antigravityCustomModel.trim()
        : this.antigravityModelChoice;
    },

    get antigravitySettingsDirty() {
      return !!this.antigravityConfig && this.antigravitySettingsText !== this.antigravityConfig.content;
    },

    setAntigravityModelDraft(model) {
      this.antigravityCustomModel = model;
      this.antigravityModelChoice = model && !this.antigravityModels.includes(model) ? '__custom__' : model;
    },

    applyAntigravityConfig(config) {
      this.antigravityConfig = config;
      this.antigravitySettingsText = config.content;
      this.setAntigravityModelDraft(config.model);
    },

    async loadAntigravityConfig() {
      if (this.antigravityConfigBusy) return;
      if (this.antigravitySettingsDirty &&
          !(await this.askConfirm('放弃未保存的 JSON 修改并重新读取文件？', { title: '重新读取 Antigravity 配置', confirmText: '重新读取' }))) return;
      this.antigravityConfigBusy = true;
      this.antigravityConfigError = '';
      try {
        this.applyAntigravityConfig(await GetAntigravityConfig());
      } catch (e) {
        this.antigravityConfigError = `读取配置失败：${e}`;
      } finally {
        this.antigravityConfigBusy = false;
      }
    },

    async loadAntigravityModels() {
      if (this.antigravityModelsLoading) return;
      this.antigravityModelsLoading = true;
      this.antigravityModelsError = '';
      try {
        const models = await ListAntigravityModels();
        const draft = this.antigravityModelDraft;
        this.antigravityModels = models;
        this.setAntigravityModelDraft(draft);
      } catch (e) {
        this.antigravityModelsError = String(e);
      } finally {
        this.antigravityModelsLoading = false;
      }
    },

    async saveAntigravityConfig(modelOnly, model = this.antigravityModelDraft) {
      if (this.antigravityConfigBusy || !this.antigravityConfig) return;
      if (modelOnly && this.antigravitySettingsDirty) return;
      this.antigravityConfigBusy = true;
      this.antigravityConfigError = '';
      try {
        const revision = this.antigravityConfig.revision;
        const config = modelOnly
          ? await SetAntigravityModel(model, revision)
          : await SaveAntigravityConfig(this.antigravitySettingsText, revision);
        this.applyAntigravityConfig(config);
        this.showSuccess(modelOnly ? '已保存 Antigravity 默认模型' : '已保存 Antigravity 配置');
      } catch (e) {
        this.antigravityConfigError = `保存失败：${e}`;
      } finally {
        this.antigravityConfigBusy = false;
      }
    },

    usagePill(pct) {
      if (pct >= 80) return 'usage-high';
      if (pct >= 50) return 'usage-mid';
      return 'usage-low';
    },

    // ── Config file editors ────────────────────────────────────────────
    async openClaudeSettings() {
      this.claudeSettingsOpen = true;
      try {
        this.claudeSettingsContent = await GetClaudeSettings();
      } catch (e) {
        this.showError(`读取 Claude settings 失败: ${e}`);
      }
    },

    async saveClaudeSettings() {
      this.claudeSettingsSaving = true;
      try {
        await SaveClaudeSettings(this.claudeSettingsContent);
        this.showSuccess('Claude Code 配置已保存');
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.claudeSettingsSaving = false;
      }
    },

    async openCodexConfig() {
      this.codexConfigOpen = true;
      try {
        this.codexConfigContent = await GetCodexConfig();
      } catch (e) {
        this.showError(`读取 Codex 配置失败: ${e}`);
      }
    },

    async saveCodexConfig() {
      this.codexConfigSaving = true;
      try {
        await SaveCodexConfig(this.codexConfigContent);
        this.showSuccess('Codex 配置已保存');
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.codexConfigSaving = false;
      }
    },
  };
}
