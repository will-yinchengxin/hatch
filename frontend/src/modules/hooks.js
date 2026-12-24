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
  let loading = 0;
  return {
    // Hooks management
    hooks: [],
    hooksStats: { total: 0, claude: 0, codex: 0 },
    hooksLoading: false,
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
      this.hooksLoading = ++loading > 0;
      try {
        const result = await reads.load('hooks', () => Promise.all([
          ListHooks(), GetHookEventSupport(), GetHookTemplates(),
        ]), { ttl: 250 });
        if (result) {
          const [hooks, support, templates] = result;
          this.hooks = hooks || [];
          this.hookEventSupport = support || [];
          this.hookTemplates = templates || [];
        }
        await this.loadHooksStats();
      } catch (e) {
        this.showError(`加载 Hooks 失败: ${e}`);
      } finally {
        this.hooksLoading = --loading > 0;
      }
    },

    clearHookReads() { reads.clear(); },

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
      this.hookSaving = true;
      try {
        const hook = this.hookFromForm();
        const existing = this.hooks.find(h => h.id === hook.id);
        await SaveHook(hook);
        this.clearHookReads();
        // Re-read the saved id (backend may generate one for new hooks).
        const saved = (await ListHooks()).find(h =>
          h.id === hook.id || (hook.id === '' && h.name === hook.name));
        const id = saved ? saved.id : hook.id;
        const resynced = [];
        if (existing?.enabledInClaude && this.hookEventSupports(hook.event, 'claude')) {
          await SetHookEnabled(id, 'claude', true);
          this.clearHookReads();
          resynced.push('Claude Code');
        }
        if (existing?.enabledInCodex && this.hookEventSupports(hook.event, 'codex')) {
          await SetHookEnabled(id, 'codex', true);
          this.clearHookReads();
          resynced.push('Codex');
        }
        await this.loadHooks({ afterWrite: true });
        this.resetHookEditor();
        const note = resynced.length ? `，已同步到 ${resynced.join(' / ')}` : '';
        this.showSuccess(`Hook「${hook.name || id}」已保存${note}`);
      } catch (e) {
        this.showError(`保存 Hook 失败: ${e}`);
      } finally {
        this.hookSaving = false;
      }
    },

    async deleteHook(id) {
      if (!(await this.askConfirm(`删除 Hook「${id}」？已同步到 Claude / Codex 的条目也会一并移除。`))) return;
      try {
        await DeleteHook(id);
        await this.loadHooks({ afterWrite: true });
        this.showSuccess(`Hook「${id}」已删除`);
      } catch (e) {
        this.showError(`删除 Hook 失败: ${e}`);
      }
    },

    async toggleHookSync(id, target, enabled) {
      const key = id + ':' + target;
      this.hookSyncBusy = { ...this.hookSyncBusy, [key]: true };
      try {
        await SetHookEnabled(id, target, enabled);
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
