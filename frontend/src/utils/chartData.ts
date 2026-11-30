export type ChartPoint = [number, number]

export function cleanPoints(points: ChartPoint[] = []): ChartPoint[] {
  return points.filter(([t, v]) => Number.isFinite(t) && Number.isFinite(v)).sort((a, b) => a[0] - b[0])
}

export function chartDomain(series: { points: ChartPoint[] }[], unit = 1) {
  let t0 = Infinity, t1 = -Infinity, max = 1
  for (const s of series) for (const [t, v] of s.points) {
    t0 = Math.min(t0, t); t1 = Math.max(t1, t); max = Math.max(max, v / unit)
  }
  if (!Number.isFinite(t0)) return null
  const raw = max / 3, magnitude = 10 ** Math.floor(Math.log10(raw))
  const normalized = raw / magnitude
  const step = (normalized <= 1 ? 1 : normalized <= 2 ? 2 : normalized <= 2.5 ? 2.5 : normalized <= 5 ? 5 : 10) * magnitude
  return { t0, t1: t1 > t0 ? t1 : t0 + 60, max: Math.ceil(max / step) * step * unit, step: step * unit }
}

export function nearestPoint(points: ChartPoint[], time: number): ChartPoint | undefined {
  if (!points.length) return undefined
  let lo = 0, hi = points.length - 1
  while (lo < hi) { const mid = Math.floor((lo + hi) / 2); if (points[mid]![0] < time) lo = mid + 1; else hi = mid }
  const right = points[lo]!, left = points[Math.max(0, lo - 1)]!
  return time - left[0] <= right[0] - time ? left : right
}

export function hourLabel(iso: string) {
  return new Date(iso).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
}
