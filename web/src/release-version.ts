import type { NodeRow, Release } from './models'

export const normalizeVersion = (version: string) => version.trim().replace(/^[vV]/, '')

export function displayVersion(version: string) {
  const normalized = normalizeVersion(version)
  return /^\d+\.\d+\.\d+(?:-.+)?$/.test(normalized) ? 'v' + normalized : version
}

function semanticVersion(version: string) {
  const parts = /^(\d+)\.(\d+)\.(\d+)(?:-(.+))?$/.exec(normalizeVersion(version))
  if (parts?.[4] && /(?:^|[.-])(?:smoke|dev)(?:[.-]|$)/i.test(parts[4])) return null
  return parts
}

export function compareVersion(target: string, current: string): number | undefined {
  if (normalizeVersion(target) === normalizeVersion(current)) return 0
  const a = semanticVersion(target), b = semanticVersion(current)
  if (!a || !b) return undefined
  for (let i = 1; i <= 3; i++) {
    const left = BigInt(a[i]), right = BigInt(b[i])
    if (left !== right) return left > right ? 1 : -1
  }
  const left = a[4], right = b[4]
  if (left === right) return 0
  return !left ? 1 : !right ? -1 : left > right ? 1 : -1
}

export const matchesWorker = (release: Release, node: NodeRow) =>
  release.os === node.os && release.arch === node.arch

export const nodeRecovering = (node: NodeRow & { recovery?: { state: string } }) =>
  !!node.recovery && node.recovery.state !== 'complete'

export function latestCompatible(releases: Release[], node: Pick<NodeRow, 'os' | 'arch'>) {
  return releases.filter((release) => release.os === node.os && release.arch === node.arch)
    .sort((a, b) => compareVersion(b.version, a.version) ?? 0)[0]
}

export const availableUpgrade = (releases: Release[], node: NodeRow) =>
  latestCompatible(releases.filter((release) => (compareVersion(release.version, node.version) ?? 0) > 0), node)
