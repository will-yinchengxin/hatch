const pageSearchSelector = 'input:is([type="search"], .wb-search, .memo-search, .search-input, [data-page-search])';
const selectableInputTypes = ['text', 'search', 'tel', 'url'];

function isSearchTarget(el) {
  return el?.isConnected && el.getClientRects().length > 0 &&
    !el.matches?.(':disabled') && !el.disabled && !el.closest('.search-bar-overlay') &&
    (el.tagName === 'TEXTAREA' || (el.tagName === 'INPUT' && selectableInputTypes.includes(el.type)));
}

export function searchState() {
  return {
    searchOpen: false,
    searchReplaceMode: false,
    searchQuery: '',
    searchReplaceText: '',
    searchMatches: [],
    searchCurrentIdx: -1,
    searchActiveEl: null,
    searchMatchedValue: '',

    get searchCanReplace() {
      return isSearchTarget(this.searchActiveEl) && !this.searchActiveEl.readOnly;
    },

    setupSearchShortcuts() {
      const previous = window.__hatchSearchKeys;
      if (previous) window.removeEventListener('keydown', previous, true);
      window.__hatchSearchKeys = (e) => {
        if (!e.metaKey || e.altKey || e.ctrlKey || e.isComposing) return;
        const key = e.key.toLowerCase();
        if (key !== 'f' && key !== 'r') return;
        if (this.confirmDialog.open || this.topModal) return;
        if (key === 'r' && !this.searchOpen && !isSearchTarget(document.activeElement)) return;
        e.preventDefault();
        this.openSearchBar(key === 'r');
      };
      window.addEventListener('keydown', window.__hatchSearchKeys, true);
    },

    openSearchBar(replaceMode) {
      const el = document.activeElement;
      if (!el?.closest('.search-bar-overlay')) {
        this.searchActiveEl = isSearchTarget(el) ? el : null;
        if (!this.searchActiveEl && !replaceMode) {
          const pageSearch = Array.from(document.querySelectorAll(pageSearchSelector))
            .find(input => isSearchTarget(input) && !input.readOnly && getComputedStyle(input).visibility === 'visible');
          if (pageSearch) {
            if (this.searchOpen) this.closeSearchBar();
            pageSearch.focus();
            pageSearch.select();
            return;
          }
        }
      }
      this.searchReplaceMode = replaceMode && this.searchCanReplace;
      this.searchOpen = true;
      this.updateSearchMatches();
      this.$nextTick(() => {
        const input = document.getElementById('search-bar-input');
        if (!this.searchOpen || this.confirmDialog.open || this.topModal) return;
        input?.focus();
        input?.select();
      });
    },

    closeSearchBar() {
      const el = this.searchActiveEl;
      this.searchOpen = false;
      this.searchQuery = '';
      this.searchReplaceText = '';
      this.searchMatches = [];
      this.searchCurrentIdx = -1;
      this.searchActiveEl = null;
      this.searchMatchedValue = '';
      if (isSearchTarget(el)) el.focus({ preventScroll: true });
    },

    updateSearchMatches(nextOffset = 0) {
      const text = isSearchTarget(this.searchActiveEl) ? this.searchActiveEl.value : '';
      const query = this.searchQuery;
      const matches = [];
      for (let idx = 0; query && idx < text.length;) {
        const pos = text.indexOf(query, idx);
        if (pos === -1) break;
        const end = pos + query.length;
        // A match crossing the replacement boundary must not consume the next hit.
        if (pos < nextOffset && end > nextOffset) {
          idx = nextOffset;
          continue;
        }
        matches.push({ start: pos, end });
        idx = end;
      }
      this.searchMatchedValue = text;
      this.searchMatches = matches;
      this.searchCurrentIdx = matches.findIndex(match => match.start >= nextOffset);
      this.highlightSearchMatch();
    },

    highlightSearchMatch() {
      const el = this.searchActiveEl;
      const match = this.searchMatches[this.searchCurrentIdx];
      if (!match || !isSearchTarget(el)) return;
      // Set the selection without focusing the editor, even while the query changes.
      el.setSelectionRange(match.start, match.end);
      if (el.tagName === 'TEXTAREA') {
        const ratio = match.start / Math.max(1, el.value.length);
        el.scrollTop = (el.scrollHeight - el.clientHeight) * ratio;
      }
    },

    moveSearchMatch(direction) {
      if (!isSearchTarget(this.searchActiveEl) || this.searchActiveEl.value !== this.searchMatchedValue) {
        this.updateSearchMatches();
        this.searchCurrentIdx = -1;
      }
      const length = this.searchMatches.length;
      if (!length) return;
      const current = this.searchCurrentIdx < 0 && direction < 0 ? 0 : this.searchCurrentIdx;
      this.searchCurrentIdx = (current + direction + length) % length;
      this.highlightSearchMatch();
      document.getElementById('search-bar-input')?.focus({ preventScroll: true });
    },

    searchNext() { this.moveSearchMatch(1); },
    searchPrev() { this.moveSearchMatch(-1); },

    searchReplaceOne() {
      if (!this.searchCanReplace) return;
      const el = this.searchActiveEl;
      if (el.value !== this.searchMatchedValue) this.updateSearchMatches();
      const match = this.searchMatches[this.searchCurrentIdx];
      if (!match) return;
      const replacement = this.searchReplaceText;
      el.value = el.value.slice(0, match.start) + replacement + el.value.slice(match.end);
      el.dispatchEvent(new Event('input', { bubbles: true }));
      this.updateSearchMatches(match.start + replacement.length);
    },

    searchReplaceAll() {
      if (!this.searchCanReplace || !this.searchQuery) return;
      const el = this.searchActiveEl;
      const parts = el.value.split(this.searchQuery);
      if (parts.length < 2) return;
      el.value = parts.join(this.searchReplaceText);
      el.dispatchEvent(new Event('input', { bubbles: true }));
      this.updateSearchMatches();
      this.showSuccess(`已替换 ${parts.length - 1} 处`);
    },
  };
}
