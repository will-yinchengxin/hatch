import test from 'node:test';
import assert from 'node:assert/strict';
import { searchState } from './src/modules/search.js';

function fixture(value, query, replacement = '') {
  let focused = false;
  const editor = {
    tagName: 'TEXTAREA',
    isConnected: true,
    getClientRects: () => [{}],
    closest: () => null,
    value,
    focus() { focused = true; },
    setSelectionRange() {},
    dispatchEvent() {},
  };
  const state = Object.assign(searchState(), {
    searchActiveEl: editor,
    searchQuery: query,
    searchReplaceText: replacement,
    showSuccess() {},
  });
  return { state, editor, focused: () => focused };
}

test('matching keeps editor focus untouched and counts non-overlapping hits', () => {
  const { state, focused } = fixture('aaaaa', 'aa');
  state.updateSearchMatches();
  assert.equal(focused(), false);
  assert.deepEqual(state.searchMatches, [{ start: 0, end: 2 }, { start: 2, end: 4 }]);
});

test('replace one advances past the replacement even if it contains the search term', () => {
  const { state, editor } = fixture('a a', 'a', 'aa');
  state.updateSearchMatches();
  state.searchReplaceOne();
  state.searchReplaceOne();
  state.searchReplaceOne();
  assert.equal(editor.value, 'aa aa');
});

test('replace actions leave protected text untouched', () => {
  for (const restriction of [{ readOnly: true }, { disabled: true }, { tagName: 'INPUT', type: 'password' }]) {
    const { state, editor } = fixture('abc abc', 'abc', 'done');
    state.updateSearchMatches();
    Object.assign(editor, restriction);
    state.searchReplaceOne();
    state.searchReplaceAll();
    assert.equal(editor.value, 'abc abc');
  }
});

test('reopening from either overlay input retains the editor and selects the existing query', t => {
  const { state, editor } = fixture('one two one', 'one');
  const query = {
    focus() { document.activeElement = this; },
    select() { this.selected = true; },
    closest: () => ({}),
  };
  const originalDocument = globalThis.document;
  globalThis.document = { activeElement: editor, getElementById: () => query };
  t.after(() => { globalThis.document = originalDocument; });
  Object.assign(state, { $nextTick: fn => fn(), confirmDialog: { open: false } });

  state.openSearchBar(false);
  assert.equal(document.activeElement, query);
  document.activeElement = { closest: () => ({}) };
  state.openSearchBar(true);
  assert.equal(state.searchReplaceMode, true);
  assert.equal(state.searchActiveEl, editor);

  state.openSearchBar(false);
  assert.equal(document.activeElement, query);
  assert.equal(query.selected, true);
  assert.equal(state.searchQuery, 'one');
  assert.equal(state.searchMatches.length, 2);
});

test('shrinking a match rescans at the replacement boundary and highlights the next hit', () => {
  const { state, editor } = fixture('aaaa', 'aa', 'a');
  let selection;
  editor.setSelectionRange = (...range) => { selection = range; };
  state.updateSearchMatches();
  state.searchReplaceOne();
  assert.equal(editor.value, 'aaa');
  assert.deepEqual(state.searchMatches, [{ start: 1, end: 3 }]);
  assert.equal(state.searchCurrentIdx, 0);
  assert.deepEqual(selection, [1, 3]);
  state.searchReplaceOne();
  assert.equal(editor.value, 'aa');
  assert.equal(state.searchCurrentIdx, -1);
});
