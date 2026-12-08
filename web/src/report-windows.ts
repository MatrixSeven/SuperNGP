export const reportWindows = [
  ['1h', '近 1 小时'],
  ['24h', '近 24 小时'],
  ['7d', '近 7 天'],
  ['30d', '近 30 天'],
  ['90d', '近 90 天'],
] as const

export type ReportRange = (typeof reportWindows)[number][0]

export const reportMinutes: Record<ReportRange, number> = {
  '1h': 60, '24h': 1440, '7d': 10080, '30d': 43200, '90d': 129600,
}

export const readReportRange = (value: string | null) => reportWindows.find(([key]) => key === value)?.[0] || '1h'
