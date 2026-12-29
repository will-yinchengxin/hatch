import {
  CleanupMemoFiles,
  DeleteMemo,
  DeleteMemoAttachment,
  DeleteVocabEntry,
  GetMemoAttachmentThumbnail,
  GetMemoSettings,
  ImportAndAttachMemoFile,
  ListMemos,
  ListVocabEntries,
  LookupVocabWord,
  MarkMemoDone,
  OpenMemoAttachment,
  PickDirectory,
  PickFile,
  ReviewVocabEntry,
  SaveMemo,
  SaveMemoSettings,
  SaveVocabEntry,
  SpeakVocabWord,
  SuggestVocabEntry,
} from '../api.js';
import { createByteLRU, createKeyedLoader } from '../lib/ipc-guard.js';

const todoPages = ['today', 'upcoming', 'done'];

export function memoState() {
  const reads = createKeyedLoader();
  const thumbnails = createByteLRU(16 * 1024 * 1024);
  let vocabLoaded = false;
  let vocabIndex, vocabReview, vocabFiltered, vocabWindow;
  let vocabSearchTimer, vocabClockTimer;
  const attachmentDrafts = new Map();
  let submittedFields;
  const writes = new Map();
  const failedDrafts = new Map();
  const failedImports = new Set();
  let quickWrite;

  // Only user-editable fields participate. Status and attachments have
  // their own serialized operations and metadata may change on the server.
  function draftFields(d) {
    return JSON.stringify([d.title, d.body, d.date, d.tagsRaw, d.reminderLocal, d.reminderMode, d.priority]);
  }

  // Only one pending draft per memo. Status, attachment and delete
  // operations are never dropped, and are applied in submission order.
  function enqueue(vm, id, op) {
    let queue = writes.get(id);
    if (!queue) {
      queue = { pending: [], revision: 0 };
      writes.set(id, queue);
    }
    if (queue.deleting) return queue.done;
    if (op.snapshot) {
      op.revision = ++queue.revision;
      queue.latest = op.snapshot;
      const previous = queue.pending.findIndex(write => write.snapshot);
      if (previous >= 0) queue.pending.splice(previous, 1);
    }
    if (op.deleting) queue.deleting = true;
    queue.pending.push(op);
    if (vm.memoDraft?.id === id) vm.memoDraftSaving = true;
    return queue.done ??= drain(vm, id, queue);
  }

  async function drain(vm, id, queue) {
    try {
      while (queue.pending.length) {
        const op = queue.pending.shift();
        try {
          if (!op.snapshot) {
            await op.run();
            continue;
          }
          // Rebase fields owned by earlier operations at dispatch time.
          const row = vm.memos.find(m => m.id === id) || op.snapshot;
          const saved = await SaveMemo({ ...op.snapshot, status: row.status, attachments: row.attachments || [] });
          if (saved.id !== id) throw new Error('返回的待办与保存请求不匹配');
          vm.replaceMemo(saved);
          failedDrafts.delete(id);
          if (op.revision !== queue.revision) continue;
          if (vm.memoDraft?.id === id) vm.memoDraftError = '';
          if (vm.memoDraft === op.draft) {
            vm.memoDraftBaseline = op.fields;
            const { reminderAt, reminderSentAt, updatedAt } = saved;
            Object.assign(op.draft, { reminderAt, reminderSentAt, updatedAt });
          }
        } catch (error) {
          if (op.snapshot && op.revision !== queue.revision) continue;
          const message = '保存失败: ' + error;
          if (op.snapshot) {
            failedDrafts.set(id, { snapshot: op.snapshot, message });
            if (vm.memoDraft?.id === id) vm.memoDraftError = message;
          }
          vm.showError(message);
        }
      }
    } finally {
      writes.delete(id);
      if (vm.memoDraft?.id === id) vm.memoDraftSaving = false;
    }
  }

  return {
    // Memo module: todos (today / upcoming / done) + word book + flashcard review
    memoSubTab: 'today',      // today | upcoming | done | words | review | storage
    memos: [],
    memoTodosReady: false,
    memoLoadCount: 0,
    memoSearch: '',
    memoQuickSubmitting: false,
    memoQuick: '',            // quick-add text, parsed by parseQuickTodo
    memoDraft: null,          // editable copy of the selected todo; fields auto-save
    memoDraftSaving: false,
    memoDraftError: '',
    memoDraftBaseline: '',
    get memoDraftDirty() {
      return !!this.memoDraft && (draftFields(this.memoDraft) !== this.memoDraftBaseline ||
        (!!this.memoDraftError && failedDrafts.has(this.memoDraft.id)));
    },
    memoAttachmentForm: { path: '' },
    memoSettings: { filesDir: '', retainDays: 90, autoCleanup: true },
    memoSettingsSaving: false,
    memoSettingsSnapshot: '',
    memoThumbnailRevision: 0,
    vocabEntries: [],
    vocabSearchInput: '',
    vocabEffectiveQuery: '',
    vocabDateBucket: Math.floor(Date.now() / 1000),
    get vocabSearch() { return this.vocabSearchInput; },
    set vocabSearch(value) { this.setVocabSearch(value, false); },
    vocabFilter: 'all',       // all | due | new | mastered
    vocabLimit: 40,
    vocabQuick: '',
    vocabDraft: null,         // selected or new word (explicit save)
    vocabDraftSnapshot: '',
    vocabRequestSeq: 0,
    vocabRevisions: {},
    vocabLookupBusy: false,
    vocabAIBusy: false,
    vocabSaving: false,
    reviewBusy: false,
    review: { queue: [], index: 0, revealed: false, tally: { hard: 0, known: 0, mastered: 0 } },

    // ── Memo: todos ────────────────────────────────────────────────────
    get memoOverdue() {
      const today = this.todayDate();
      return this.memos.filter(m => m.status !== 'done' && m.date && m.date < today)
        .sort((a, b) => a.date.localeCompare(b.date) || (a.reminderAt || 0) - (b.reminderAt || 0));
    },

    get memoTodayOpen() {
      const today = this.todayDate();
      return this.memos.filter(m => m.status !== 'done' && (m.date === today || !m.date)).sort(this.memoOrder);
    },

    get memoTodayCount() {
      return this.memoOverdue.length + this.memoTodayOpen.length;
    },

    get memoUpcoming() {
      const today = this.todayDate();
      return this.memos.filter(m => m.status !== 'done' && m.date > today)
        .sort((a, b) => a.date.localeCompare(b.date) || this.memoOrder(a, b));
    },

    get memoQuickParsed() {
      return this.parseQuickTodo(this.memoQuick);
    },

    // Groups for the current todo view; a search query spans every todo.
    get memoGroups() {
      const q = this.memoSearch.trim().toLowerCase();
      if (q) {
        const hits = this.memos.filter(m => [m.title, m.body, ...(m.tags || [])].some(v => (v || '').toLowerCase().includes(q)))
          .sort((a, b) => (a.status === 'done') - (b.status === 'done') || b.date.localeCompare(a.date));
        return hits.length ? [{ key: 'q', label: '搜索结果', items: hits, showDate: true }] : [];
      }
      const today = this.todayDate();
      if (this.memoSubTab === 'today') {
        const groups = [];
        if (this.memoOverdue.length) groups.push({ key: 'overdue', label: '已过期', tone: 'warn', items: this.memoOverdue, showDate: true });
        if (this.memoTodayOpen.length) groups.push({ key: 'today', label: '今天', items: this.memoTodayOpen });
        const doneToday = this.memos.filter(m => m.status === 'done' && m.date === today);
        if (doneToday.length) groups.push({ key: 'done', label: '今天已完成', tone: 'muted', items: doneToday });
        return groups;
      }
      const byDate = new Map();
      const list = this.memoSubTab === 'upcoming'
        ? this.memoUpcoming
        : this.memos.filter(m => m.status === 'done').sort((a, b) => b.date.localeCompare(a.date) || (b.updatedAt || 0) - (a.updatedAt || 0)).slice(0, 200);
      for (const m of list) {
        if (!byDate.has(m.date)) byDate.set(m.date, { key: m.date, label: this.memoDateLabel(m.date, true), items: [] });
        byDate.get(m.date).items.push(m);
      }
      return [...byDate.values()];
    },

    // ── Memo: words ────────────────────────────────────────────────────
    setVocabSearch(text, debounce = true) {
      clearTimeout(vocabSearchTimer);
      this.vocabSearchInput = text;
      const query = text.trim().toLowerCase();
      if (debounce) this.vocabLimit = 40;
      if (debounce && query) {
        vocabSearchTimer = setTimeout(() => { this.vocabEffectiveQuery = query; }, 120);
      } else {
        this.vocabEffectiveQuery = query;
      }
    },

    replaceVocabEntries(rows) {
      this.vocabEntries = rows;
      this.refreshVocabClock();
    },

    refreshVocabClock(now = Date.now()) {
      clearTimeout(vocabClockTimer);
      this.vocabDateBucket = Math.floor(now / 1000);
      const midnight = new Date(now);
      midnight.setHours(24, 0, 0, 0);
      let next = midnight.getTime();
      for (const entry of this.vocabEntries) {
        const due = entry.nextReviewAt * 1000;
        if (due > now && due < next) next = due;
      }
      vocabClockTimer = setTimeout(() => this.refreshVocabClock(), next - now);
      vocabClockTimer?.unref?.();
    },

    get vocabIndex() {
      // Replacing the list publishes a new revision for all derived views.
      const entries = this.vocabEntries;
      if (vocabIndex?.entries !== entries) {
        const lower = text => (text || '').toLowerCase();
        const rows = entries.map(entry => ({
          entry, word: lower(entry.word),
          terms: [entry.chinese, entry.example, ...(entry.tags || [])].map(lower),
        }));
        vocabIndex = { entries, rows, byID: new Map(entries.map(entry => [entry.id, entry])) };
      }
      return vocabIndex;
    },

    get vocabReview() {
      const index = this.vocabIndex, dateBucket = this.vocabDateBucket;
      if (vocabReview?.index !== index || vocabReview.dateBucket !== dateBucket) {
        const due = [];
        let fresh = 0, mastered = 0;
        for (const { entry } of index.rows) {
          if (!entry.nextReviewAt || entry.nextReviewAt <= dateBucket) due.push(entry);
          if (!entry.lastReviewedAt) fresh++;
          if ((entry.reviewLevel || 0) >= 6) mastered++;
        }
        vocabReview = { index, dateBucket, due, options: [
          { id: 'all', label: '全部', count: index.rows.length },
          { id: 'due', label: '待复习', count: due.length },
          { id: 'new', label: '新词', count: fresh },
          { id: 'mastered', label: '已掌握', count: mastered },
        ] };
      }
      return vocabReview;
    },

    get vocabFilterOptions() { return this.vocabReview.options; },

    filterVocabRows(rows, query, filter, dateBucket) {
      return rows.filter(({ entry, word, terms }) => {
        if (filter === 'due' && entry.nextReviewAt && entry.nextReviewAt > dateBucket) return false;
        if (filter === 'new' && entry.lastReviewedAt) return false;
        if (filter === 'mastered' && (entry.reviewLevel || 0) < 6) return false;
        return !query || word.includes(query) || terms.some(text => text.includes(query));
      }).sort((a, b) =>
        (query ? Number(b.word.startsWith(query)) - Number(a.word.startsWith(query)) : 0) ||
        (b.entry.createdAt || 0) - (a.entry.createdAt || 0)
      ).map(row => row.entry);
    },

    get vocabView() {
      const index = this.vocabIndex;
      const { vocabEffectiveQuery: query, vocabFilter: filter, vocabDateBucket: dateBucket, vocabLimit: limit } = this;
      if (vocabFiltered?.index !== index || vocabFiltered.query !== query ||
          vocabFiltered.filter !== filter || vocabFiltered.dateBucket !== dateBucket) {
        vocabFiltered = { index, query, filter, dateBucket, rows: this.filterVocabRows(index.rows, query, filter, dateBucket) };
      }
      const filtered = vocabFiltered.rows;
      if (vocabWindow?.filtered !== filtered || vocabWindow.limit !== limit) {
        const visible = filtered.slice(0, limit);
        vocabWindow = { filtered, limit, visible, total: filtered.length, remaining: filtered.length - visible.length };
      }
      return vocabWindow;
    },

    get filteredVocabEntries() { return this.vocabView.filtered; },
    get visibleVocab() { return this.vocabView.visible; },

    get vocabDraftDirty() {
      return !!this.vocabDraft && JSON.stringify(this.vocabDraft) !== this.vocabDraftSnapshot;
    },

    get vocabDraftDuplicate() {
      const d = this.vocabDraft;
      if (!d || d.id) return null;
      const w = (d.word || '').trim().toLowerCase();
      return w ? this.vocabEntries.find(v => (v.word || '').toLowerCase() === w) || null : null;
    },

    get reviewCard() {
      const r = this.review;
      if (!r.queue.length || r.index >= r.queue.length) return null;
      return this.vocabIndex.byID.get(r.queue[r.index]) || null;
    },

    get reviewDueEntries() { return this.vocabReview.due; },

    // ── Memo module ────────────────────────────────────────────────────────
    get memoSettingsDirty() {
      return !!this.memoSettingsSnapshot && JSON.stringify(this.memoSettings) !== this.memoSettingsSnapshot;
    },

    loadMemoModule() {
      const tasks = [];
      if (todoPages.includes(this.memoSubTab) || !this.memoTodosReady) tasks.push(this.loadMemoTodos());
      if (['words', 'review'].includes(this.memoSubTab) || !vocabLoaded) tasks.push(this.loadMemoVocab());
      if (this.memoSubTab === 'storage') tasks.push(this.loadMemoSettings());
      return Promise.all(tasks);
    },

    async loadMemoResource(key, read, apply) {
      if (this.rootDestroyed) return;
      this.memoLoadCount++;
      try {
        const value = await reads.load(key, read);
        if (value !== undefined) apply(value);
      } catch (e) {
        this.showError(`加载备忘录失败: ${e}`);
      } finally { this.memoLoadCount--; }
    },

    loadMemoTodos() {
      return this.loadMemoResource('todos', ListMemos, rows => {
        this.memos = rows || [];
        this.memoTodosReady = true;
      });
    },

    loadMemoVocab() {
      return this.loadMemoResource('vocab', ListVocabEntries, rows => {
        this.replaceVocabEntries(rows || []);
        vocabLoaded = true;
      });
    },

    loadMemoSettings() {
      return this.loadMemoResource('settings', GetMemoSettings, settings => {
        if (settings && !this.memoSettingsDirty) {
          this.memoSettings = settings;
          this.memoSettingsSnapshot = JSON.stringify(settings);
        }
      });
    },

    onMemoReminder() {
      reads.invalidate('todos');
      if (this.memoTodosReady || this.tab === 'memo') return this.loadMemoTodos();
    },

    clearMemoReads() {
      reads.clear();
      this.invalidateMemoThumbnails();
      this.memoTodosReady = false;
      clearTimeout(vocabSearchTimer);
      clearTimeout(vocabClockTimer);
      this.vocabEffectiveQuery = this.vocabSearch.trim().toLowerCase();
      vocabLoaded = false;
    },

    todayDate() {
      const d = new Date();
      const mm = String(d.getMonth() + 1).padStart(2, '0');
      const dd = String(d.getDate()).padStart(2, '0');
      return `${d.getFullYear()}-${mm}-${dd}`;
    },

    unixToLocalInput(unix) {
      if (!unix) return '';
      const d = new Date(unix * 1000);
      const pad = (n) => String(n).padStart(2, '0');
      return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
    },

    localInputToUnix(value) {
      if (!value) return 0;
      const ts = new Date(value).getTime();
      return Number.isFinite(ts) ? Math.floor(ts / 1000) : 0;
    },

    parseTags(raw) {
      return (raw || '').split(/[,，\s]+/).map(s => s.trim()).filter(Boolean);
    },

    tagsRaw(tags) {
      return (tags || []).join(', ');
    },

    // ── Memo: navigation + labels ─────────────────────────────────────
    async flushMemoWrites() {
      // A new item or another edit can arrive while a different queue drains.
      while (writes.size || quickWrite) {
        const pending = Array.from(writes.values(), queue => queue.done);
        if (quickWrite) pending.push(quickWrite);
        await Promise.allSettled(pending);
      }
    },

    get memoWritesPending() {
      return !!(this.vocabSaving || this.memoSettingsSaving || this.reviewBusy || this.memoDraftSaving ||
        this.memoQuickSubmitting || writes.size || quickWrite);
    },

    get memoTodoDirty() {
      return !!(this.memoDraftDirty || failedDrafts.size || failedImports.size || attachmentDrafts.size ||
        this.memoQuick.trim() || this.memoAttachmentForm.path.trim());
    },

    async memoCanLeave() {
      if (this.vocabSaving || this.memoSettingsSaving) return false;
      await this.flushMemoWrites();
      if (this.memoWritesPending) return false;
      const todoDirty = this.memoTodoDirty;
      if (todoDirty && !(await this.askConfirm('待办、快速添加或附件中还有未保存的修改。放弃这些修改？',
        { title: '放弃未保存的备忘录？', confirmText: '放弃修改' }))) return false;
      const settingsDirty = this.memoSettingsDirty;
      const vocabDirty = this.vocabDraftDirty;
      if ((settingsDirty || vocabDirty) &&
          !(await this.confirmDiscard(settingsDirty ? '备忘录存储设置' : '单词草稿'))) return false;
      if (this.memoWritesPending) return false;
      this.discardMemoDrafts();
      return true;
    },

    discardMemoDrafts() {
      if (this.memoTodoDirty) {
        failedDrafts.clear();
        failedImports.clear();
        this.memoQuick = '';
        attachmentDrafts.clear();
        const saved = this.memos.find(row => row.id === this.memoDraft?.id);
        this.resetMemoDetail();
        if (saved) this.selectMemo(saved);
      }
      if (this.vocabDraftDirty) this.resetVocabDraft();
      if (this.memoSettingsDirty) this.memoSettings = JSON.parse(this.memoSettingsSnapshot);
    },

    async memoGo(sub, { checked = false } = {}) {
      if (!checked && !(await this.canLeaveCurrentView({ targetTab: 'memo', targetSub: sub }))) return false;
      if (sub !== this.memoSubTab) this.scrollPageTop();
      this.memoSubTab = sub;
      this.memoSearch = '';
      if (!todoPages.includes(sub)) this.closeMemoDetail();
      if (sub !== 'words') this.resetVocabDraft();
      this.loadMemoModule();
      if (sub === 'today' || sub === 'upcoming') this.$nextTick(() => this.$refs.memoQuickInput?.focus({ preventScroll: true }));
      return true;
    },

    // Undone first by priority (high → low), then reminder time, then newest.
    memoOrder(a, b) {
      const rank = { high: 0, normal: 1, low: 2 };
      return (rank[a.priority || 'normal'] - rank[b.priority || 'normal'])
        || ((a.reminderAt || Infinity) - (b.reminderAt || Infinity))
        || ((b.createdAt || 0) - (a.createdAt || 0));
    },

    ymd(d) {
      return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
    },

    memoDateLabel(date, long = false) {
      if (!date) return '无日期';
      const today = new Date(); today.setHours(0, 0, 0, 0);
      const d = new Date(date + 'T00:00:00');
      if (Number.isNaN(d.getTime())) return date;
      const diff = Math.round((d - today) / 86400000);
      const week = '日一二三四五六'[d.getDay()];
      const md = `${d.getMonth() + 1}月${d.getDate()}日`;
      if (diff === 0) return '今天';
      if (diff === 1) return long ? `明天 · ${md}` : '明天';
      if (diff === 2) return long ? `后天 · ${md}` : '后天';
      if (diff === -1) return '昨天';
      if (diff > 2 && diff < 7) return long ? `周${week} · ${md}` : `周${week}`;
      if (diff < -1) return long ? md : `${-diff} 天前`;
      return long ? `${md} · 周${week}` : md;
    },

    // Time only when the reminder falls on the todo's own date (or today).
    memoTimeLabel(unix, date = '') {
      if (!unix) return '';
      const d = new Date(unix * 1000);
      const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
      const day = this.ymd(d);
      return day === date || day === this.todayDate() ? hm : `${this.memoDateLabel(day)} ${hm}`;
    },

    memoIsOverdue(item) {
      return item.status !== 'done' && !!item.date && item.date < this.todayDate();
    },

    memoReminderPast(item) {
      return item.status !== 'done' && item.reminderAt && item.reminderAt * 1000 < Date.now();
    },

    // ── Memo: quick add with natural-language parsing ─────────────────
    // "明天 9:30 交周报 #工作 !高" → { title, date, time, tags, priority }.
    // Recognises 今天/明天/后天/大后天, (下)周X/星期X, YYYY-MM-DD, M月D日, M/D,
    // HH:MM, (上午|下午|晚上)H点(半|M分), #tag, !高/!低/!!.
    parseQuickTodo(text, now = new Date()) {
      let rest = ` ${String(text || '')} `;
      const out = { title: '', date: '', time: '', tags: [], priority: 'normal' };
      const take = (re, fn) => { rest = rest.replace(re, (...m) => { fn(...m); return ' '; }); };
      const base = new Date(now); base.setHours(0, 0, 0, 0);
      const setDays = n => { const d = new Date(base); d.setDate(d.getDate() + n); out.date = this.ymd(d); };

      take(/\s#([^\s#!]+)/g, (_, t) => out.tags.push(t));
      take(/\s(?:!{2,}|!(?:高|high|急|1))(?=\s)/gi, () => { out.priority = 'high'; });
      take(/\s!(?:低|low|3)(?=\s)/gi, () => { out.priority = 'low'; });
      // 今晚 / 明早 carry both a day and a part of day ("今晚8点" → today 20:00).
      let impliedPart = '', hadPart = false;
      take(/(今晚|今早|明晚|明早)/, (_, w) => { setDays(w[0] === '明' ? 1 : 0); impliedPart = w[1] === '晚' ? '晚上' : '早上'; });
      take(/(大后天|后天|明天|明日|今天|今日)/, (_, w) => setDays({ 今天: 0, 今日: 0, 明天: 1, 明日: 1, 后天: 2, 大后天: 3 }[w]));
      take(/(下)?(?:周|星期|礼拜)([一二三四五六日天])/, (_, next, w) => {
        const target = '一二三四五六日'.indexOf(w === '天' ? '日' : w); // Monday = 0
        const todayIdx = (base.getDay() + 6) % 7;
        if (next) { setDays(7 - todayIdx + target); return; }  // that day of next week
        const diff = target - todayIdx;
        setDays(diff > 0 ? diff : diff + 7);                    // next occurrence
      });
      take(/(\d{4})-(\d{1,2})-(\d{1,2})/, (_, y, m, d) => { out.date = `${y}-${m.padStart(2, '0')}-${d.padStart(2, '0')}`; });
      take(/(\d{1,2})月(\d{1,2})[日号]?/, (_, m, d) => {
        let y = base.getFullYear();
        const cand = new Date(y, +m - 1, +d);
        if (cand < base) y += 1;
        out.date = `${y}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`;
      });
      take(/\s(\d{1,2})\/(\d{1,2})(?=\s)/, (_, m, d) => {
        let y = base.getFullYear();
        if (new Date(y, +m - 1, +d) < base) y += 1;
        out.date = `${y}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`;
      });
      take(/(凌晨|上午|早上|中午|下午|傍晚|晚上)?\s*(\d{1,2})(?::|：)(\d{2})/, (_, part, h, m) => { hadPart = !!(part || impliedPart); out.time = this.quickTime(part || impliedPart, +h, +m); });
      if (!out.time) take(/(凌晨|上午|早上|中午|下午|傍晚|晚上)?\s*(\d{1,2})\s*点\s*(半|(\d{1,2})\s*分?)?/, (_, part, h, half, m) => {
        hadPart = !!(part || impliedPart);
        out.time = this.quickTime(part || impliedPart, +h, half === '半' ? 30 : (+m || 0));
      });
      if (!out.date) setDays(this.memoSubTab === 'upcoming' ? 1 : 0);
      // A bare "8点" typed for today after 8:00 means the evening, not a time already past.
      if (out.time && !hadPart && out.date === this.ymd(now)) {
        const [h, m] = out.time.split(':').map(Number);
        if (h < 12 && h * 60 + m < now.getHours() * 60 + now.getMinutes()) out.time = this.quickTime('晚上', h, m);
      }
      out.title = rest.replace(/\s+/g, ' ').trim();
      return out;
    },

    quickTime(part, h, m) {
      if (['下午', '傍晚', '晚上'].includes(part) && h < 12) h += 12;
      if (part === '中午' && h < 6) h += 12;
      if (h > 23 || m > 59) return '';
      return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`;
    },

    async addQuickMemo(event) {
      if (event?.repeat || event?.isComposing || event?.keyCode === 229 || this.memoQuickSubmitting) return;
      event?.preventDefault?.();
      const submittedText = this.memoQuick;
      const p = this.memoQuickParsed;
      if (!p.title) { this.showError('写一点待办内容'); return; }
      const reminderAt = p.time ? this.localInputToUnix(`${p.date}T${p.time}`) : 0;
      this.memoQuickSubmitting = true;
      try {
        quickWrite = SaveMemo({
          id: '', title: p.title, body: '', date: p.date, status: 'todo', priority: p.priority,
          tags: p.tags, reminderAt, reminderMode: 'both', attachments: [],
        });
        const saved = await quickWrite;
        this.replaceMemo(saved);
        if (this.memoQuick === submittedText) this.memoQuick = '';
        const where = p.date === this.todayDate() ? '今天' : this.memoDateLabel(p.date, true);
        this.showSuccess(`已添加到${where}${p.time ? ' · ' + p.time + ' 提醒' : ''}`);
      } catch (e) {
        this.showError(`添加失败: ${e}`);
      } finally {
        quickWrite = undefined;
        this.memoQuickSubmitting = false;
      }
    },

    // ── Memo: detail panel (auto-save) ────────────────────────────────
    // Escape and selection changes can remove the input before change fires.
    // Compare against the last submission, including writes still in flight.
    preserveMemoDetail() {
      const draft = this.memoDraft;
      if (!draft) return true;
      if (draftFields(draft) !== submittedFields) {
        if (!draft.title?.trim()) {
          this.memoDraftError = '标题不能为空，请补充标题后再关闭。';
          return false;
        }
        this.saveMemoDraft();
      }
      if (this.memoAttachmentForm.path.trim()) attachmentDrafts.set(draft.id, this.memoAttachmentForm);
      return true;
    },

    selectMemo(item) {
      if (!this.preserveMemoDetail()) return;
      const queue = writes.get(item.id);
      this.memoDraftSaving = !!queue;
      const failed = failedDrafts.get(item.id);
      const latest = queue?.latest || failed?.snapshot;
      if (latest) item = { ...latest, status: item.status, attachments: item.attachments };
      this.memoDraftError = failed?.message || '';
      this.memoDraft = {
        ...item,
        tagsRaw: this.tagsRaw(item.tags),
        reminderLocal: this.unixToLocalInput(item.reminderAt),
        reminderMode: item.reminderMode || 'both',
        priority: item.priority || 'normal',
        attachments: [...(item.attachments || [])],
      };
      this.memoDraftBaseline = draftFields(this.memoDraft);
      submittedFields = this.memoDraftBaseline;
      this.memoAttachmentForm = attachmentDrafts.get(item.id) || { path: '' };
      attachmentDrafts.delete(item.id);
      this.scrollStackedDetail?.('.memo-todo-detail');
    },

    closeMemoDetail() {
      if (this.preserveMemoDetail()) this.resetMemoDetail();
    },

    resetMemoDetail() {
      this.memoDraftSaving = false;
      this.memoDraft = null;
      this.memoAttachmentForm = { path: '' };
    },

    replaceMemo(saved) {
      reads.invalidate('todos');
      const i = this.memos.findIndex(m => m.id === saved.id);
      if (i >= 0) this.memos.splice(i, 1, saved); else this.memos = [saved, ...this.memos];
      this.memos = [...this.memos];
    },

    async saveMemoDraft() {
      const d = this.memoDraft;
      if (!d) return;
      this.memoDraftError = '';
      if (!d.title.trim()) {
        d.title = this.memos.find(item => item.id === d.id)?.title || '';
        this.memoDraftError = '标题不能为空，已恢复保存的标题。';
        return;
      }
      const { tagsRaw, reminderLocal, ...rest } = d;
      const reminderAt = this.localInputToUnix(reminderLocal);
      const snapshot = {
        ...rest,
        title: d.title.trim(),
        date: d.date || this.todayDate(),
        tags: this.parseTags(tagsRaw),
        reminderAt,
        reminderSentAt: reminderAt !== (rest.reminderAt || 0) ? 0 : rest.reminderSentAt,
      };
      submittedFields = draftFields(d);
      return enqueue(this, d.id, { snapshot, draft: d, fields: submittedFields });
    },

    async toggleMemoDone(item) {
      const hadTodayTodos = this.memoTodayCount > 0;
      const fxGeneration = this.moduleEggFxGeneration;
      const done = item.status !== 'done';
      return enqueue(this, item.id, { run: async () => {
        try {
          const saved = await MarkMemoDone(item.id, done);
          const completingToday = hadTodayTodos && saved.status === 'done' && this.memoTodayCount > 0;
          this.replaceMemo(saved);
          if (this.memoDraft?.id === saved.id) this.memoDraft.status = saved.status;
          if (completingToday && this.memoTodayCount === 0 && fxGeneration === this.moduleEggFxGeneration) {
            this.triggerModuleEggFx?.('memo', 240);
          }
        } catch (e) {
          this.showError(`更新状态失败: ${e}`);
        }
      } });
    },

    async deleteMemoItem(item) {
      if (!(await this.askConfirm(`删除「${item.title}」及其托管附件？此操作不可撤销。`))) return;
      return enqueue(this, item.id, { deleting: true, run: async () => {
        try {
          await DeleteMemo(item.id);
          failedDrafts.delete(item.id);
          failedImports.delete(item.id);
          attachmentDrafts.delete(item.id);
          reads.invalidate('todos');
          const current = this.memos.find(row => row.id === item.id);
          for (const att of [...(item.attachments || []), ...(current?.attachments || [])]) {
            this.invalidateMemoThumbnails(att.id);
          }
          this.memos = this.memos.filter(m => m.id !== item.id);
          if (this.memoDraft?.id === item.id) this.resetMemoDetail();
          this.showSuccess('已删除');
        } catch (e) {
          this.showError(`删除失败: ${e}`);
        }
      } });
    },

    async pickMemoAttachment() {
      const id = this.memoDraft?.id;
      if (!id) return;
      const form = this.memoAttachmentForm;
      try {
        const path = await PickFile('选择附件文件', '', '', '');
        if (path && this.memoDraft?.id === id && this.memoAttachmentForm === form) form.path = path;
      } catch (e) { this.showError(`选择附件失败：${e}`); }
    },

    async addMemoAttachment() {
      const path = (this.memoAttachmentForm.path || '').trim();
      if (!path || !this.memoDraft) return;
      const kind = /^https?:\/\//.test(path) ? 'link' : /\.(png|jpe?g|gif|webp|heic|bmp|svg)$/i.test(path) ? 'image' : 'file';
      const id = this.memoDraft.id;
      const form = this.memoAttachmentForm;
      const version = (form.version || 0) + 1;
      form.version = version;
      return enqueue(this, id, { run: async () => {
        try {
          const saved = await ImportAndAttachMemoFile(id, path, '', kind);
          if (saved.id !== id) throw new Error('返回的待办与附件请求不匹配');
          failedImports.delete(id);
          this.replaceMemo(saved);
          if (this.memoDraft?.id === id) this.memoDraft.attachments = [...(saved.attachments || [])];
          if (version === form.version && form.path.trim() === path) {
            form.path = '';
            if (attachmentDrafts.get(id) === form) attachmentDrafts.delete(id);
          }
        } catch (e) {
          failedImports.add(id);
          this.showError('添加附件失败: ' + e);
        }
      } });
    },

    async removeMemoAttachment(att) {
      const d = this.memoDraft;
      if (!d) return;
      if (!(await this.askConfirm(`移除附件「${att.label || att.url || '附件'}」？托管目录中的副本也会被删除。`, { title: '移除附件', confirmText: '移除' }))) return;
      return enqueue(this, d.id, { run: async () => {
        try {
          const saved = await DeleteMemoAttachment(d.id, att.id);
          this.invalidateMemoThumbnails(att.id);
          this.replaceMemo(saved);
          if (this.memoDraft?.id === d.id) this.memoDraft.attachments = [...(saved.attachments || [])];
        } catch (e) {
          this.showError(`移除附件失败: ${e}`);
        }
      } });
    },

    async openMemoAttachment(att) {
      try {
        await OpenMemoAttachment(att);
      } catch (e) {
        this.showError(`打开附件失败: ${e}`);
      }
    },

    async loadMemoThumbnail(att) {
      if (this.rootDestroyed || att.kind !== 'image' || att.cleanedAt) return;
      const key = 'thumbnail:' + att.id;
      const cached = thumbnails.get(key);
      if (cached) return cached;
      try {
        const url = await reads.load(key, () => GetMemoAttachmentThumbnail(att, 320));
        if (!url) return;
        thumbnails.set(key, url);
        this.memoThumbnailRevision++;
        return url;
      } catch (_) {}
    },

    memoThumbnail(att) {
      // The cache lives outside Alpine; this revision invalidates mounted views.
      if (!this.memoThumbnailRevision || att.kind !== 'image') return;
      return thumbnails.get('thumbnail:' + att.id);
    },

    invalidateMemoThumbnails(id) {
      if (id !== undefined) {
        reads.invalidate('thumbnail:' + id);
        thumbnails.delete('thumbnail:' + id);
      } else {
        reads.invalidatePrefix('thumbnail:');
        thumbnails.clear();
      }
      this.memoThumbnailRevision++;
    },

    attachmentIcon(att) {
      if (att.kind === 'link') return '🔗';
      if (att.kind === 'image') return '🖼';
      return '📄';
    },

    // ── Memo: word book ───────────────────────────────────────────────
    vocabToDraft(v) {
      return {
        ...v,
        word: v.word || '', chinese: v.chinese || '', phonetic: v.phonetic || '', partOfSpeech: v.partOfSpeech || '',
        example: v.example || '', audioUrl: v.audioUrl || '',
        collocations: (v.collocations || []).map(c => ({ pattern: c.pattern || '', meaning: c.meaning || '', example: c.example || '' })),
        tagsRaw: this.tagsRaw(v.tags),
      };
    },

    async selectVocab(v) {
      if (this.vocabDraft?.id === v.id) {
        this.scrollStackedDetail?.('.vocab-detail');
        return true;
      }
      if (!(await this.closeVocabDetail())) return false;
      this.vocabDraft = this.vocabToDraft(v);
      this.vocabDraftSnapshot = JSON.stringify(this.vocabDraft);
      this.scrollStackedDetail?.('.vocab-detail');
      return true;
    },

    resetVocabDraft() {
      this.invalidateVocabRequest();
      this.vocabDraft = null;
      this.vocabRevisions = {};
    },

    async closeVocabDetail() {
      if (this.vocabSaving) return false;
      if (this.vocabDraftDirty && !(await this.confirmDiscard('单词草稿'))) return false;
      this.resetVocabDraft();
      return true;
    },

    // Quick capture: existing word → open it; new word → draft + dictionary + AI.
    async startVocabCapture() {
      const word = this.vocabQuick.trim();
      if (!word || this.vocabLookupBusy || this.vocabAIBusy) return;
      if (!(await this.closeVocabDetail()) || this.vocabLookupBusy || this.vocabAIBusy) return;
      const existing = this.vocabEntries.find(v => (v.word || '').toLowerCase() === word.toLowerCase());
      if (existing) {
        this.vocabQuick = '';
        this.vocabSearch = '';
        this.vocabFilter = 'all';
        await this.selectVocab(existing);
        this.showSuccess(`「${existing.word}」已在单词本中`);
        return;
      }
      this.vocabDraft = this.vocabToDraft({ id: '', word });
      const draft = this.vocabDraft;
      this.vocabDraftSnapshot = '';
      this.vocabQuick = '';
      this.scrollStackedDetail?.('.vocab-detail');
      const revisions = { ...this.vocabRevisions };
      const lookup = this.lookupVocab(true);
      const seq = this.vocabRequestSeq;
      await lookup;
      if (seq === this.vocabRequestSeq && this.aiReady && this.vocabDraft === draft &&
          draft.word.trim() === word && !draft.chinese) await this.suggestVocab(true, revisions);
    },

    vocabEdited(field) {
      this.vocabRevisions[field] = (this.vocabRevisions[field] || 0) + 1;
      if (field === 'word') this.invalidateVocabRequest();
    },

    invalidateVocabRequest() {
      this.vocabRequestSeq++;
      this.vocabLookupBusy = this.vocabAIBusy = false;
    },

    lookupVocab(quiet = false) {
      return this.fillVocabDraft(false, quiet);
    },

    suggestVocab(quiet = false, revisions) {
      return this.fillVocabDraft(true, quiet, revisions);
    },

    async fillVocabDraft(ai, quiet, revisions = { ...this.vocabRevisions }) {
      const draft = this.vocabDraft;
      const queryWord = draft?.word.trim();
      if (!queryWord || (ai && !this.aiReady) || this.vocabLookupBusy || this.vocabAIBusy) return;
      const seq = ++this.vocabRequestSeq;
      const current = () => seq === this.vocabRequestSeq && this.vocabDraft === draft &&
        draft.word.trim() === queryWord && revisions.word === this.vocabRevisions.word;
      const before = JSON.parse(JSON.stringify(draft));
      const untouched = key => revisions[key] === this.vocabRevisions[key] &&
        JSON.stringify(draft[key]) === JSON.stringify(before[key]);
      const busy = ai ? 'vocabAIBusy' : 'vocabLookupBusy';
      this[busy] = true;
      try {
        const r = ai ? await SuggestVocabEntry(this.vocabDraftPayload(before)) : await LookupVocabWord(queryWord);
        if (!current()) return;
        for (const key of ['phonetic', 'partOfSpeech', 'audioUrl']) {
          if (untouched(key) && !draft[key] && r[key]) draft[key] = r[key];
        }
        if (ai) {
          for (const key of ['chinese', 'example']) {
            if (untouched(key) && r[key]) draft[key] = r[key];
          }
          if (!quiet) this.showSuccess('AI 已补全，确认后保存');
        } else if (untouched('definitions')) {
          draft.definitions = r.definitions || [];
        }
        if (untouched('collocations') && (ai || !draft.collocations.length) && r.collocations?.length) {
          draft.collocations = r.collocations.map(c => ({ pattern: c.pattern || '', meaning: c.meaning || '', example: c.example || '' }));
        }
      } catch (e) {
        if (current() && (ai || !quiet)) this.showError((ai ? 'AI 补全失败: ' : '词典查询失败: ') + e);
      } finally {
        if (seq === this.vocabRequestSeq) this[busy] = false;
      }
    },

    vocabDraftPayload(d) {
      const { tagsRaw, definitions, ...rest } = d;
      return {
        ...rest,
        word: d.word.trim(),
        tags: this.parseTags(tagsRaw),
        collocations: d.collocations.filter(c => c.pattern.trim() || c.meaning.trim()),
      };
    },

    async saveVocabDraft() {
      if (this.vocabSaving || this.vocabLookupBusy || this.vocabAIBusy) return;
      const d = this.vocabDraft;
      if (!d?.word.trim()) return;
      this.vocabSaving = true;
      try {
        const saved = await SaveVocabEntry(this.vocabDraftPayload(d));
        reads.invalidate('vocab');
        const i = this.vocabEntries.findIndex(v => v.id === saved.id);
        const rows = [...this.vocabEntries];
        if (i >= 0) rows[i] = saved; else rows.unshift(saved);
        this.replaceVocabEntries(rows);
        this.vocabDraft = this.vocabToDraft(saved);
        this.vocabDraftSnapshot = JSON.stringify(this.vocabDraft);
        this.showSuccess(i >= 0 ? '已保存' : '已加入单词本，可在「复习」中练习');
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.vocabSaving = false;
      }
    },

    async deleteVocab(v) {
      if (!(await this.askConfirm(`从单词本删除「${v.word}」及其复习记录？`, { title: '删除单词', confirmText: '删除' }))) return;
      try {
        await DeleteVocabEntry(v.id);
        reads.invalidate('vocab');
        this.replaceVocabEntries(this.vocabEntries.filter(x => x.id !== v.id));
        if (this.vocabDraft?.id === v.id) this.resetVocabDraft();
        this.showSuccess('已删除');
      } catch (e) {
        this.showError(`删除失败: ${e}`);
      }
    },

    vocabLevelTitle(v) {
      if (!v.lastReviewedAt) return '还没复习过';
      const next = v.nextReviewAt ? new Date(v.nextReviewAt * 1000) : null;
      const due = !next || v.nextReviewAt <= this.vocabDateBucket;
      return `熟练度 ${v.reviewLevel || 0} · ` + (due ? '现在可复习' : `下次复习 ${this.memoDateLabel(this.ymd(next), true)}`);
    },

    async speakVocabWord(entry) {
      const word = (entry?.word || '').trim();
      if (!word) { this.showError('英文单词不能为空'); return; }
      try {
        await SpeakVocabWord(word);
      } catch (e) {
        this.showError(`系统发音失败: ${e}`);
      }
    },

    playVocabAudio(entry) {
      const url = entry.audioUrl || entry.audioURL;
      if (!url) {
        this.speakVocabWord(entry);
        return;
      }
      new Audio(url).play().catch(() => this.speakVocabWord(entry));
    },

    // ── Memo: flashcard review (mirrors memo.ApplyReview intervals) ───
    startReview(n) {
      if (this.reviewBusy) return;
      const queue = [...this.reviewDueEntries]
        .sort((a, b) => (a.nextReviewAt || 0) - (b.nextReviewAt || 0) || (a.createdAt || 0) - (b.createdAt || 0))
        .slice(0, n)
        .map(v => v.id);
      this.review = { queue, index: 0, revealed: false, tally: { hard: 0, known: 0, mastered: 0 } };
      this.playReviewCard();
    },

    exitReview() {
      this.review = { queue: [], index: 0, revealed: false, tally: { hard: 0, known: 0, mastered: 0 } };
    },

    playReviewCard() {
      this.$nextTick(() => {
        if (this.tab === 'memo' && this.memoSubTab === 'review' && this.reviewCard) this.playVocabAudio(this.reviewCard);
      });
    },

    reviewIntervalLabel(v, result) {
      const level = v.reviewLevel || 0;
      const days = result === 'known' ? 3 + (level + 1) * 2 : 14 + (level + 2) * 3;
      return `${days} 天后`;
    },

    async gradeReview(result) {
      const card = this.reviewCard;
      const review = this.review;
      if (!card || !review.revealed || this.reviewBusy) return;
      this.reviewBusy = true;
      try {
        const saved = await ReviewVocabEntry(card.id, result);
        reads.invalidate('vocab');
        const i = this.vocabEntries.findIndex(v => v.id === saved.id);
        if (i >= 0) {
          const rows = [...this.vocabEntries];
          rows[i] = saved;
          this.replaceVocabEntries(rows);
        }
        if (this.review !== review) return;
        review.tally[result]++;
        review.index++;
        review.revealed = false;
        this.playReviewCard();
      } catch (e) {
        this.showError(`保存复习结果失败: ${e}`);
      } finally {
        this.reviewBusy = false;
      }
    },

    reviewKey(e) {
      if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing || e.repeat) return;
      if (this.tab !== 'memo' || this.memoSubTab !== 'review' || !this.reviewCard || this.reviewBusy) return;
      if (this.confirmDialog.open || this.palette.open || this.newScript.open || this.topModal || this.searchOpen || this.quickAIOpen) return;
      if (/^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement?.tagName)) return;
      if (e.key === ' ' || e.key === 'Enter') {
        if (document.activeElement?.closest('button, a, [role="button"]')) return;
        e.preventDefault();
        if (!this.review.revealed) this.review.revealed = true;
      } else if (this.review.revealed && ['1', '2', '3'].includes(e.key)) {
        e.preventDefault();
        this.gradeReview({ 1: 'hard', 2: 'known', 3: 'mastered' }[e.key]);
      }
    },

    async pickMemoFilesDir() {
      if (!this.memoSettingsSnapshot || this.memoSettingsSaving) return;
      const form = this.memoSettings;
      try {
        const path = await PickDirectory('选择附件托管目录', form.filesDir);
        if (path && this.memoSettings === form && !this.memoSettingsSaving) form.filesDir = path;
      } catch (e) { this.showError(`选择附件托管目录失败：${e}`); }
    },

    async saveMemoSettingsForm() {
      if (this.memoSettingsSaving || !this.memoSettingsDirty) return;
      this.memoSettingsSaving = true;
      try {
        const settings = { ...this.memoSettings };
        const previous = JSON.parse(this.memoSettingsSnapshot);
        if (!Number.isSafeInteger(settings.retainDays) || settings.retainDays < 1) {
          this.showError('附件保留天数必须是正整数');
          return;
        }
        if (settings.autoCleanup && (!previous.autoCleanup || settings.retainDays < previous.retainDays)) {
          const before = previous.autoCleanup ? `${previous.retainDays} 天` : '未启用自动清理';
          if (!(await this.askConfirm(
            `备忘录附件 ${before} → ${settings.retainDays} 天。保存后将立即永久清理超期附件，保留备忘录文字。`,
            { title: '更改附件保留策略？', confirmText: '保存并清理' },
          ))) return;
        }
        await SaveMemoSettings(settings.filesDir, settings.retainDays, !!settings.autoCleanup);
        this.memoSettingsSnapshot = JSON.stringify(settings);
        reads.invalidate('settings');
        this.invalidateMemoThumbnails();
        await this.loadMemoSettings();
        this.showSuccess('备忘录存储设置已保存');
      } catch (e) {
        this.showError(`保存存储设置失败: ${e}`);
      } finally {
        this.memoSettingsSaving = false;
      }
    },

    async cleanupMemoFilesNow() {
      if (!(await this.askConfirm('要删除已超过保留期限的备忘录附件吗？', { title: '清理过期附件', confirmText: '立即清理' }))) return;
      try {
        const n = await CleanupMemoFiles();
        this.showSuccess(`已清理 ${n || 0} 个附件文件`);
      } catch (e) {
        this.showError(`清理附件失败: ${e}`);
      } finally {
        // Cleanup can remove some files even if another removal fails.
        this.invalidateMemoThumbnails();
        reads.invalidate('todos');
        await this.loadMemoTodos();
        if (this.memoDraft) {
          const saved = this.memos.find(item => item.id === this.memoDraft.id);
          if (saved) this.memoDraft.attachments = saved.attachments || [];
          for (const att of this.memoDraft.attachments) this.loadMemoThumbnail(att);
        }
      }
    },
  };
}
