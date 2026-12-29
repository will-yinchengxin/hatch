const CELL_BUDGET = 4_000_000;
export const DIFF_PAGE_SIZE = 400;

// Display only two lines of context around each change.
export function diffText(before, after) {
  const stats = { add: 0, del: 0 };
  if (before === after) return { changed: false, rows: [], stats, truncated: false };

  const oldLines = before ? before.split('\n') : [];
  const newLines = after ? after.split('\n') : [];
  let start = 0, oldEnd = oldLines.length, newEnd = newLines.length;
  while (start < oldEnd && start < newEnd && oldLines[start] === newLines[start]) start++;
  while (oldEnd > start && newEnd > start && oldLines[oldEnd - 1] === newLines[newEnd - 1]) {
    oldEnd--;
    newEnd--;
  }
  const n = oldEnd - start, m = newEnd - start;
  if (n * m > CELL_BUDGET) {
    return {
      changed: true, rows: [], stats, truncated: true,
      message: `第 ${start + 1} 行起的变化区间过大（原有 ${n} 行，修改后 ${m} 行）。请查看完整原文和修改内容。`,
    };
  }

  // A flat table also keeps highly asymmetric input within the memory budget.
  const width = m + 1;
  const lcs = n && m ? new Uint16Array((n + 1) * width) : null;
  for (let i = n - 1; m && i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      const cell = i * width + j;
      lcs[cell] = oldLines[start + i] === newLines[start + j]
        ? 1 + lcs[cell + width + 1]
        : Math.max(lcs[cell + width], lcs[cell + 1]);
    }
  }

  const rows = [];
  function context(count, textAt, leading = false, trailing = false) {
    const head = leading ? 0 : Math.min(count, 2);
    const tail = trailing ? 0 : Math.min(count - head, 2);
    for (let k = 0; k < head; k++) rows.push({ type: 'same', text: textAt(k) });
    const skipped = count - head - tail;
    if (skipped) rows.push({ type: 'gap', text: `… ${skipped} 行未改动` });
    for (let k = count - tail; k < count; k++) rows.push({ type: 'same', text: textAt(k) });
  }
  context(start, k => oldLines[k], true);
  let i = 0, j = 0;
  while (i < n || j < m) {
    if (i < n && j < m && oldLines[start + i] === newLines[start + j]) {
      const from = i;
      do { i++; j++; } while (i < n && j < m && oldLines[start + i] === newLines[start + j]);
      context(i - from, k => oldLines[start + from + k]);
    } else if (j === m || (i < n && lcs[(i + 1) * width + j] >= lcs[i * width + j + 1])) {
      rows.push({ type: 'del', text: oldLines[start + i++] });
      stats.del++;
    } else {
      rows.push({ type: 'add', text: newLines[start + j++] });
      stats.add++;
    }
  }
  context(oldLines.length - oldEnd, k => oldLines[oldEnd + k], false, true);
  return { changed: true, rows, stats, truncated: false };
}

export function diffWindow(diff, limit = DIFF_PAGE_SIZE) {
  const total = diff.rows.length;
  const visible = total > limit ? diff.rows.slice(0, limit) : diff.rows;
  return { visible, remaining: total - visible.length };
}
