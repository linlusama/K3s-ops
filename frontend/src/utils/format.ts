// 展示格式化：资源量、时间、时长。纯函数，无依赖。

/** millicores → "1.2 核" / "350m" */
export function fmtCores(milli: number | undefined | null): string {
  if (milli == null) return '—'
  if (milli >= 1000) {
    const c = milli / 1000
    return (c >= 10 ? Math.round(c) : Math.round(c * 10) / 10) + ' 核'
  }
  return Math.round(milli) + 'm'
}

/** bytes → "1.2 Gi" / "512 Mi" */
export function fmtBytes(b: number | undefined | null): string {
  if (b == null) return '—'
  const gi = 1024 ** 3
  const mi = 1024 ** 2
  const ki = 1024
  if (b >= gi) return (b / gi).toFixed(b / gi >= 10 ? 0 : 1) + ' Gi'
  if (b >= mi) return (b / mi).toFixed(b / mi >= 10 ? 0 : 1) + ' Mi'
  if (b >= ki) return Math.round(b / ki) + ' Ki'
  return b + ' B'
}

/** RFC3339 → 本地时刻 "HH:mm:ss" */
export function fmtTime(iso: string | undefined | null): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (isNaN(+d)) return '—'
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

/** RFC3339 → 本地日期时间 "MM-dd HH:mm" */
export function fmtDateTime(iso: string | undefined | null): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (isNaN(+d)) return '—'
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** RFC3339 → 相对年龄 "9d" / "3h" / "12m" / "5s" */
export function fmtAge(iso: string | undefined | null): string {
  if (!iso) return '—'
  const ms = Date.now() - new Date(iso).getTime()
  if (isNaN(ms)) return '—'
  const s = Math.floor(ms / 1000)
  if (s < 60) return s + 's'
  const m = Math.floor(s / 60)
  if (m < 60) return m + 'm'
  const h = Math.floor(m / 60)
  if (h < 48) return h + 'h'
  return Math.floor(h / 24) + 'd'
}

/** 百分比（0-100，一位小数；分母为 0 → null 表示未知） */
export function pct(part: number, whole: number): number | null {
  if (!whole) return null
  return Math.round((part / whole) * 1000) / 10
}
