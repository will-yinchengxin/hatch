import {
  DeleteHook,
  GetHookEventSupport,
  GetHookTemplates,
  GetHooksStats,
  ListHooks,
  SaveHook,
  SetHookEnabled,
  SuggestHookEdit,
  SuggestHookFromDescription,
} from '../api.js';
import { createKeyedLoader } from '../lib/ipc-guard.js';

export function hooksState() {
  const reads = createKeyedLoader();
  let loadSeq = 0;
  return {
    // Hooks management
    hooks: [],
    hooksStats: { total: 0, claude: 0, codex: 0 },
    hooksLoading: false,
    hooksLoaded: false,
    hooksLoadError: '',
    hooksAuxError: '',
    hookSyncFailures: [],
    hooksSearch: '',
    hooksFilter: 'all',          // 'all' | 'claude' | 'codex'
    hookEventSupport: [],        // [{event,label,claude,codex,matcherHint}]
    hookTemplates: [],
    hookTemplateGalleryOpen: false,
    hookEditOpen: false,
    hookEditIsNew: false,
    hookSnapshot: '',
    hookForm: null,              // editing draft
    hookSaving: false,
    hookSyncBusy: {},            // { "id:target": true }
    hookSuggestDesc: '',
    hookSuggestBusy: false,
    hookAIInstruction: '',       // AI optimize bar inside the editor
    hookAIBusy: false,

    // ── Hooks management ──────────────────────────────────────────────
    async loadHooksStats() {
      try {
        const stats = await reads.load('stats', GetHooksStats, { ttl: 250 });
        if (stats) this.hooksStats = stats;
      } catch (_) {}
    },

    async loadHooks({ afterWrite = false } = {}) {
      if (afterWrite) reads.clear();
      const seq = ++loadSeq;
      this.hooksLoading = true;
      this.hooksLoadError = this.hooksAuxError = '';
      // Cache successful reads independently. A failed template read must be retryable immediately.
      const list = reads.load('hooks', ListHooks, { ttl: 250 }).then(hooks => {
        if (seq !== loadSeq || hooks === undefined) return;
        this.hooks = hooks || [];
        this.hooksLoaded = true;
      }, error => {
        if (seq === loadSeq) this.hooksLoadError = `加载 Hooks 失败：${error}`;
      }).finally(() => { if (seq === loadSeq) this.hooksLoading = false; });
      const [, support, templates] = await Promise.allSettled([
        list,
        reads.load('support', GetHookEventSupport, { ttl: 250 }),
        reads.load('templates', GetHookTemplates, { ttl: 250 }),
        this.loadHooksStats(),
      ]);
      if (seq !== loadSeq) return;
      const errors = [];
      if (support.status === 'rejected') errors.push('事件能力读取失败：' + support.reason);
      else if (support.value !== undefined) this.hookEventSupport = support.value || [];
      if (templates.status === 'rejected') errors.push('模板读取失败：' + templates.reason);
      else if (templates.value !== undefined) this.hookTemplates = templates.value || [];
      this.hooksAuxError = errors.join('；');
    },

    clearHookReads() {
      loadSeq++;
      this.hooksLoading = false;
      reads.clear();
    },

    hookEventSupports(event, target) {
      const info = (this.hookEventSupport || []).find(e => e.event === event);
      if (!info) return false;
      return target === 'claude' ? !!info.claude : !!info.codex;
    },

    hookEventLabel(event) {
      const info = (this.hookEventSupport || []).find(e => e.event === event);
      return info ? info.label : event;
    },

    hookMatcherHint() {
      const info = (this.hookEventSupport || []).find(e => e.event === (this.hookForm && this.hookForm.event));
      return info ? info.matcherHint : '';
    },

    hookTargetLabel(target) {
      return target === 'claude' ? 'Claude Code' : 'Codex';
    },

    blankHookForm() {
      return { id: '', name: '', description: '', event: 'PostToolUse', matcher: '', command: '', argsRaw: '', timeout: 0, statusMessage: '' };
    },

    hookFormFrom(hook) {
      return {
        id: hook.id || '',
        name: hook.name || '',
        description: hook.description || '',
        event: hook.event || 'PostToolUse',
        matcher: hook.matcher || '',
        command: hook.command || '',
        argsRaw: (hook.args || []).join('\n'),
        timeout: hook.timeout || 0,
        statusMessage: hook.statusMessage || '',
      };
    },

    hookFromForm() {
      const f = this.hookForm || {};
      return {
        id: (f.id || '').trim(),
        name: (f.name || '').trim(),
        description: (f.description || '').trim(),
        event: f.event || 'PostToolUse',
        matcher: (f.matcher || '').trim(),
        command: (f.command || '').trim(),
        args: (f.argsRaw || '').split('\n').map(s => s.trim()).filter(Boolean),
        timeout: Number(f.timeout || 0),
        statusMessage: (f.statusMessage || '').trim(),
      };
    },

    get hookEditDirty() {
      return !!this.hookForm && JSON.stringify(this.hookForm) !== this.hookSnapshot;
    },

    async canReplaceHook() {
      if (this.hookSaving || this.hookAIBusy || this.hookSuggestBusy) return false;
      return !this.hookEditDirty || await this.confirmDiscard('Hook 草稿');
    },

    setHookEditor(form, isNew, original = form) {
      this.hookForm = form;
      this.hookSnapshot = JSON.stringify(original);
      this.hookEditIsNew = isNew;
      this.hookEditOpen = true;
      this.hookAIInstruction = '';
    },

    async openNewHook() {
      if (await this.canReplaceHook()) this.setHookEditor(this.blankHookForm(), true);
    },

    async openHookEditor(hook) {
      if (await this.canReplaceHook()) this.setHookEditor(this.hookFormFrom(hook), false);
    },

    async openHookTemplate(template) {
      if (!(await this.canReplaceHook())) return;
      const copy = JSON.parse(JSON.stringify(template || {}));
      this.setHookEditor(this.hookFormFrom(copy), true, this.blankHookForm());
      this.hookTemplateGalleryOpen = false;
    },

    async closeHookEditor() {
      if (await this.canReplaceHook()) this.resetHookEditor();
    },

    resetHookEditor() {
      this.hookEditOpen = false;
      this.hookForm = null;
      this.hookEditIsNew = false;
      this.hookAIInstruction = '';
    },

    openHookTemplateGallery() { this.hookTemplateGalleryOpen = true; },
    closeHookTemplateGallery() { this.hookTemplateGalleryOpen = false; },

    async saveHook() {
      if (!this.hookForm || this.hookSaving || this.hookAIBusy || this.hookSuggestBusy) return;
      const hook = this.hookFromForm();
      const submitted = JSON.stringify(this.hookForm);
      const existing = this.hooks.find(h => h.id === hook.id);
      this.hookSaving = true;
      try {
        try {
          await SaveHook(hook);
        } catch (error) {
          this.showError(`保存 Hook 失败: ${error}`);
          return;
        }
        this.hookSnapshot = submitted;
        this.clearHookReads();
        // Sync flags belong to the registry. A failed lookup cannot undo a successful save.
        let saved = existing;
        try {
          const rows = await ListHooks();
          saved = rows?.find(h => hook.id ? h.id === hook.id : h.name === hook.name) || existing;
        } catch (error) {
          this.showError(`钩子已保存，重新读取失败：${error}`);
        }
        const id = saved?.id || hook.id;
        const synced = [];
        const failed = [];
        for (const target of ['claude', 'codex']) {
          const enabled = target === 'claude' ? saved?.enabledInClaude : saved?.enabledInCodex;
          if (!hook.id || !enabled) continue;
          if (this.hookEventSupport.some(e => e.event === hook.event) && !this.hookEventSupports(hook.event, target)) {
            failed.push({ id, target, unsupported: true, error: `不支持 ${hook.event}，请修改事件后重新保存` });
            continue;
          }
          try {
            await SetHookEnabled(id, target, true);
            this.clearHookReads();
            synced.push(this.hookTargetLabel(target));
          } catch (error) {
            failed.push({ id, target, error: String(error) });
          }
        }
        this.hookSyncFailures = [...this.hookSyncFailures.filter(f => f.id !== id), ...failed];
        if (!this.hookEditDirty) this.resetHookEditor();
        const note = synced.length ? `，已同步到 ${synced.join(' / ')}` : '';
        if (failed.length) {
          const details = failed.map(f => this.hookTargetLabel(f.target) + '（' + f.error + '）').join('、');
          this.showError(`钩子已保存，但以下客户端同步失败：${details}${note}`);
        } else {
          this.showSuccess(`Hook「${hook.name || id}」已保存${note}`);
        }
        await this.loadHooks({ afterWrite: true });
      } finally {
        this.hookSaving = false;
      }
    },

    async deleteHook(id) {
      if (this.hookSaving) return;
      if (!(await this.askConfirm(`删除 Hook「${id}」？已同步到 Claude / Codex 的条目也会一并移除。`))) return;
      try {
        await DeleteHook(id);
        this.hookSyncFailures = this.hookSyncFailures.filter(f => f.id !== id);
        await this.loadHooks({ afterWrite: true });
        this.showSuccess(`Hook「${id}」已删除`);
      } catch (e) {
        this.showError(`删除 Hook 失败: ${e}`);
      }
    },

    async toggleHookSync(id, target, enabled) {
      const key = id + ':' + target;
      if (this.hookSyncBusy[key] || this.hookSaving) return;
      this.hookSyncBusy = { ...this.hookSyncBusy, [key]: true };
      try {
        await SetHookEnabled(id, target, enabled);
        this.hookSyncFailures = this.hookSyncFailures.filter(f => f.id !== id || f.target !== target);
        this.clearHookReads();
        const idx = this.hooks.findIndex(h => h.id === id);
        if (idx >= 0) {
          const h = { ...this.hooks[idx] };
          if (target === 'claude') h.enabledInClaude = enabled;
          else h.enabledInCodex = enabled;
          this.hooks = [...this.hooks.slice(0, idx), h, ...this.hooks.slice(idx + 1)];
        }
        await this.loadHooksStats();
        const label = this.hookTargetLabel(target);
        this.showSuccess(enabled ? `Hook「${id}」已写入 ${label} 配置` : `Hook「${id}」已从 ${label} 配置移除`);
      } catch (e) {
        await this.loadHooks({ afterWrite: true });
        const failure = this.hookSyncFailures.find(f => f.id === id && f.target === target);
        if (failure && enabled) failure.error = String(e);
        this.showError(`同步 Hook 失败: ${e}`);
      } finally {
        const b = { ...this.hookSyncBusy };
        delete b[key];
        this.hookSyncBusy = b;
      }
    },

    async suggestHook() {
      if (this.hookSuggestBusy || this.hookAIBusy || this.hookSaving) return;
      const desc = (this.hookSuggestDesc || '').trim();
      if (!desc) { this.showError('请先填写钩子的自然语言描述'); return; }
      this.hookSuggestBusy = true;
      try {
        if (this.hookEditDirty && !(await this.confirmDiscard('Hook 草稿'))) return;
        const draft = await SuggestHookFromDescription(desc);
        this.setHookEditor(this.hookFormFrom(draft), true, this.blankHookForm());
        this.showSuccess('AI 已生成钩子草稿，请确认后保存');
      } catch (e) {
        this.showError(`AI 起草失败: ${e}`);
      } finally {
        this.hookSuggestBusy = false;
      }
    },

    async optimizeHookWithAI() {
      if (this.hookAIBusy || this.hookSuggestBusy || this.hookSaving) return;
      const inst = (this.hookAIInstruction || '').trim();
      if (!inst) { this.showError('请先填写优化指令'); return; }
      if (!this.hookForm) return;
      this.hookAIBusy = true;
      try {
        const draft = await SuggestHookEdit(this.hookFromForm(), inst);
        this.hookForm = this.hookFormFrom(draft);
        this.hookAIInstruction = '';
        this.showSuccess('AI 已更新草稿，请确认后保存');
      } catch (e) {
        this.showError(`AI 优化失败: ${e}`);
      } finally {
        this.hookAIBusy = false;
      }
    },

    get filteredHooks() {
      let list = this.hooks || [];
      if (this.hooksFilter === 'claude') list = list.filter(h => h.enabledInClaude);
      else if (this.hooksFilter === 'codex') list = list.filter(h => h.enabledInCodex);
      const q = (this.hooksSearch || '').trim().toLowerCase();
      if (q) {
        list = list.filter(h =>
          (h.name || '').toLowerCase().includes(q) ||
          (h.id || '').toLowerCase().includes(q) ||
          (h.event || '').toLowerCase().includes(q) ||
          (h.command || '').toLowerCase().includes(q));
      }
      return list;
    },
  };
}
