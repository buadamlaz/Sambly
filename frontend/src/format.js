import { useI18n } from './i18n'

const { t, locale } = useI18n()

const oneDecimal = (n) => n.toLocaleString(locale.value, { minimumFractionDigits: 1, maximumFractionDigits: 1, useGrouping: false })

// Shared display formatting helpers used across the file browser and its
// modals (properties panel, text editor header, ...).
export function formatSize(bytes) {
  if (bytes === null || bytes === undefined) return '—'
  if (bytes < 1024) return bytes + ' B'
  if (bytes < 1024 * 1024) return oneDecimal(bytes / 1024) + ' KB'
  if (bytes < 1024 * 1024 * 1024) return oneDecimal(bytes / 1024 / 1024) + ' MB'
  if (bytes < 1024 * 1024 * 1024 * 1024) return oneDecimal(bytes / 1024 / 1024 / 1024) + ' GB'
  return oneDecimal(bytes / 1024 / 1024 / 1024 / 1024) + ' TB'
}

export function formatRate(bytesPerSec) {
  if (bytesPerSec === null || bytesPerSec === undefined) return '—'
  return formatSize(Math.round(bytesPerSec)) + '/s'
}

export function formatPercent(n) {
  return t('common.percent', { n })
}

// 93784 -> "1d 2h 3m", in the shown language.
export function formatDuration(seconds) {
  const mins = Math.max(0, Math.floor(seconds / 60))
  const d = Math.floor(mins / 1440)
  const h = Math.floor((mins % 1440) / 60)
  return [d ? d + t('common.unit_day') : '', h ? h + t('common.unit_hour') : '', mins % 60 + t('common.unit_minute')].filter(Boolean).join(' ')
}

export function durationSince(iso) {
  return iso ? formatDuration((Date.now() - new Date(iso).getTime()) / 1000) : '—'
}

// Characters that turn the text direction around can make "gpj.exe" look
// like "exe.jpg": show them instead of obeying them.
export function safeName(name) {
  return name.replace(/[\u200E\u200F\u202A-\u202E\u2066-\u2069]/g, '\uFFFD')
}
