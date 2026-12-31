// Bottom-right toast notifications, per docs/DESIGN-SYSTEM.md: left
// status dot, 4.2s auto-dismiss, manual close.
import { reactive } from 'vue'
import { auth } from './auth'

const toasts = reactive([])
let seq = 0

function show(title, body, kind) {
  // A request that raced the session dying (api.js's own unauthorized
  // handler already bounced auth.view to 'login' and is navigating away)
  // has nothing useful to toast about here -- Login/Setup don't use
  // toasts themselves, so this only ever suppresses a stray "something
  // went wrong" that would otherwise flash on top of the login screen.
  if (auth.view !== 'app' || auth.relogin) return
  const id = ++seq
  toasts.push({ id, title, body: body || '', kind: kind || 'ok' })
  setTimeout(() => remove(id), Math.max(4200, 65 * (String(title).length + String(body || '').length)))
}

function remove(id) {
  const idx = toasts.findIndex((t) => t.id === id)
  if (idx !== -1) toasts.splice(idx, 1)
}

export function useToast() {
  return { toasts, show, remove }
}
