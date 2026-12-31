# Sambly frontend

Vue 3 + Vite. `npm ci && npm run build` writes to `../web`, which is
committed and served by the Go binary; `npm run dev` proxies `/api` to a
backend on port 7262.

- `src/styles/tokens.css` holds the colors, `controls.css` the one look of
  every button, field, badge, note and dialog title. A new control joins a
  list there instead of getting its own sizes.
- Text lives in `../locales`, embedded in the binary: rebuild it after a
  change.
