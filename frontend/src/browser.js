// "Chrome · Windows" out of a User-Agent header, '' when it says nothing known.
// The order matters: nearly every browser also names Chrome or Safari.
const BROWSERS = [
  [/Edg(e|A|iOS)?\//, 'Edge'], [/OPR\/|OPiOS\//, 'Opera'], [/SamsungBrowser\//, 'Samsung Internet'],
  [/Firefox\/|FxiOS\//, 'Firefox'], [/Chrome\/|CriOS\//, 'Chrome'], [/Version\/.*Safari\//, 'Safari'], [/^curl\//, 'curl'],
]
const SYSTEMS = [
  [/iPhone/, 'iPhone'], [/iPad/, 'iPad'], [/Android/, 'Android'], [/Windows/, 'Windows'],
  [/Macintosh/, 'macOS'], [/CrOS/, 'ChromeOS'], [/Linux/, 'Linux'],
]
const match = (list, ua) => (list.find(([re]) => re.test(ua)) || [])[1]

export function browserName(ua) {
  return [match(BROWSERS, ua || ''), match(SYSTEMS, ua || '')].filter(Boolean).join(' · ')
}
