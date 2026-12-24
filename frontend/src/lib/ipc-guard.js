// Invalidated requests may still finish on the bridge. Their callers receive
// undefined instead of an obsolete result or error.
export function createKeyedLoader() {
  const entries = new Map();
  let generation = 0;

  function load(key, read, { ttl = 0 } = {}) {
    const existing = entries.get(key);
    if (existing?.pending || existing?.expires > Date.now()) return existing.promise;
    const version = ++generation;
    const entry = { version, pending: true, expires: 0 };
    const current = () => entries.get(key)?.version === version;
    entry.promise = Promise.resolve().then(() => current() ? read() : undefined).then(value => {
      if (!current()) return undefined;
      if (ttl > 0) {
        entry.pending = false;
        entry.expires = Date.now() + ttl;
      } else entries.delete(key);
      return value;
    }, error => {
      if (!current()) return undefined;
      entries.delete(key);
      throw error;
    });
    entries.set(key, entry);
    return entry.promise;
  }

  return {
    load,
    invalidate: key => entries.delete(key),
    invalidatePrefix(prefix) {
      for (const key of entries.keys()) if (key.startsWith(prefix)) entries.delete(key);
    },
    clear: () => entries.clear(),
  };
}

const encoder = new TextEncoder();
export const byteLength = value => encoder.encode(value).length;

export function createByteLRU(maxBytes) {
  const entries = new Map();
  let bytes = 0;

  function remove(key) {
    const entry = entries.get(key);
    if (!entry) return false;
    bytes -= entry.bytes;
    return entries.delete(key);
  }

  return {
    get(key) {
      const entry = entries.get(key);
      if (!entry) return undefined;
      entries.delete(key);
      entries.set(key, entry);
      return entry.value;
    },
    set(key, value) {
      remove(key);
      const size = byteLength(value);
      if (size > maxBytes) return;
      while (bytes + size > maxBytes) remove(entries.keys().next().value);
      entries.set(key, { value, bytes: size });
      bytes += size;
    },
    delete: remove,
    clear() { entries.clear(); bytes = 0; },
    stats: () => ({ bytes, size: entries.size, maxBytes }),
  };
}

// A read can be shared, or superseded with one trailing read. Timers are
// scheduled after settlement so slow IPC never accumulates polling requests.
export function createPoller({ read, apply, onError, delay }) {
  let timer;
  let flight;
  let generation = 0;
  let repeat = false;
  let stopped = false;

  function stop() {
    clearTimeout(timer);
    generation++;
    repeat = false;
    stopped = true;
  }

  function refresh({ invalidate = false } = {}) {
    clearTimeout(timer);
    if (invalidate || stopped) generation++;
    const supersede = invalidate || stopped;
    stopped = false;
    if (flight) {
      if (supersede) repeat = true;
      return flight;
    }
    flight = Promise.resolve().then(async () => {
      try {
        while (!stopped) {
          repeat = false;
          const version = generation;
          try {
            const value = await read();
            if (generation === version) apply(value);
          } catch (error) {
            if (generation === version) onError?.(error);
          }
          if (!repeat) break;
        }
      } finally {
        flight = undefined;
        const ms = stopped ? 0 : delay();
        if (ms > 0) timer = setTimeout(refresh, ms);
      }
    });
    return flight;
  }

  function reschedule() {
    clearTimeout(timer);
    const ms = delay();
    if (!flight && ms > 0) timer = setTimeout(refresh, ms);
  }

  return { refresh, stop, reschedule };
}
