// Thin fetch wrapper for Sambly's JSON API. Sessions are HttpOnly cookies
// (credentials: 'same-origin' sends them); the CSRF token lives only in
// memory here, never a second cookie or localStorage, and is attached to
// state-changing requests. See docs/SECURITY.md.
import { auth } from './auth'
import { router } from './router'
import { useI18n } from './i18n'
import { useToast } from './toast'
import { anyUnsaved } from './unsaved'

const { t } = useI18n()

let csrfToken = null

// A session that died out from under the app (cookie expired, cleared,
// or invalidated elsewhere) used to just leave whatever screen was open
// clicking dead buttons, each one surfacing its own "unauthorized" toast
// -- the request never fails loudly enough to explain *why* nothing is
// happening. requireSession's 401 is unambiguous (every protected route
// uses the same "unauthorized" code for exactly this case, distinct from
// a login attempt's own 401 "invalid_credentials"), so this is safe to
// treat as "the session is gone, bounce to Login" globally rather than
// per-call.
function handleUnauthorized(code) {
  if (code !== 'unauthorized' || auth.view !== 'app') return
  csrfToken = null
  // Unsaved text on screen: sign in on top of it instead of replacing it.
  if (anyUnsaved()) {
    auth.relogin = true
    return
  }
  auth.view = 'login'
  router.replace('/')
}

function networkError() {
  const err = new Error(t('common.network_error'))
  err.code = 'network'
  return err
}

// Something was saved but needs attention (e.g. smbd isn't running).
function showWarning(data) {
  if (data && data.warning) useToast().show(t('common.warning_title'), data.warning, 'warn')
}

async function request(method, path, body) {
  const headers = {}
  const opts = { method, headers, credentials: 'same-origin' }
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    opts.body = JSON.stringify(body)
  }
  if (csrfToken && method !== 'GET') headers['X-CSRF-Token'] = csrfToken

  let res
  try {
    res = await fetch(path, opts)
  } catch (e) {
    throw networkError()
  }
  let data = null
  try {
    data = await res.json()
  } catch (e) {
    // No JSON body (e.g. a 204) -- leave data null.
  }

  if (!res.ok) {
    const err = new Error((data && data.message) || res.statusText)
    err.code = data && data.code
    err.status = res.status
    err.data = data
    handleUnauthorized(err.code)
    throw err
  }
  if (data && data.csrf_token) csrfToken = data.csrf_token
  showWarning(data)
  return data
}

// upload posts a multipart FormData body via XMLHttpRequest rather than
// fetch, since only XHR exposes real upload progress events -- the file
// browser's per-file progress bars need this. onProgress receives a 0-100
// integer; it's optional. signal is an AbortSignal; aborting rejects with
// code 'aborted'.
function upload(path, formData, onProgress, signal) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', path)
    xhr.withCredentials = true
    if (csrfToken) xhr.setRequestHeader('X-CSRF-Token', csrfToken)
    xhr.upload.onprogress = (e) => {
      if (onProgress && e.lengthComputable) onProgress(Math.round((e.loaded / e.total) * 100))
    }
    xhr.onload = () => {
      let data = null
      try { data = JSON.parse(xhr.responseText) } catch (e) { /* no JSON body */ }
      if (xhr.status >= 200 && xhr.status < 300) {
        if (data && data.csrf_token) csrfToken = data.csrf_token
        resolve(data)
      } else {
        const err = new Error((data && data.message) || xhr.statusText)
        err.code = data && data.code
        err.status = xhr.status
        err.data = data
        handleUnauthorized(err.code)
        reject(err)
      }
    }
    xhr.onerror = () => reject(networkError())
    xhr.onabort = () => {
      const err = new Error(t('files.upload_cancelled_toast'))
      err.code = 'aborted'
      reject(err)
    }
    if (signal) signal.addEventListener('abort', () => xhr.abort())
    xhr.send(formData)
  })
}

export const api = {
  get: (path) => request('GET', path),
  post: (path, body) => request('POST', path, body),
  put: (path, body) => request('PUT', path, body),
  del: (path) => request('DELETE', path),
  upload,
  clearCsrf: () => { csrfToken = null },
}
