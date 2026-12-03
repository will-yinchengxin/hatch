import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vite';

const partialDir = new URL('./partials/', import.meta.url);

function includePartials() {
  function expand(html, included = []) {
    return html.replace(/^[ \t]*<!-- @include ([\w-]+\.html) -->\r?\n?/gm, (_, name) => {
      if (included.includes(name)) {
        throw new Error('Circular HTML include: ' + [...included, name].join(' → '));
      }
      const content = readFileSync(new URL(name, partialDir), 'utf8');
      return expand(content, [...included, name]);
    });
  }

  return {
    name: 'hatch-html-partials',
    transformIndexHtml: {
      order: 'pre',
      handler: html => expand(html),
    },
    configureServer(server) {
      server.watcher.add(fileURLToPath(partialDir));
    },
    handleHotUpdate({ file, server }) {
      if (file.startsWith(fileURLToPath(partialDir)) && file.endsWith('.html')) {
        server.ws.send({ type: 'full-reload', path: '*' });
        return [];
      }
    },
  };
}

export default defineConfig({
  plugins: [includePartials()],
  server: {
    open: true,
  },
  build: {
    target: ['chrome87', 'edge88', 'firefox78', 'safari14'],
    // The Go backend (../src) embeds this bundle via //go:embed all:web/dist.
    outDir: '../src/web/dist',
    emptyOutDir: true,
  },
});
