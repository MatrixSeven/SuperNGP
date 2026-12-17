import assert from 'node:assert/strict'
import test from 'node:test'
import { availableNginxUpgrade, nginxChannel } from '../src/release-version.ts'

const machine = { os: 'linux', arch: 'amd64', nginxVersion: 'nginx/1.26.3' }
const pkg = (version, fields) => ({ id: version, os: 'linux', arch: 'amd64', version, ...fields })

test('Nginx channels accept only standard package and machine versions', () => {
  assert.equal(nginxChannel('1.30.9'), '稳定版')
  assert.equal(nginxChannel('nginx/1.26.3'), '稳定版')
  assert.equal(nginxChannel('1.31.0'), '主线版')
  assert.equal(nginxChannel('nginx/1.31.9'), '主线版')
  for (const version of ['', 'openresty/1.26.3', 'nginx/1.26.3-custom', '1.26', 'v1.30.9', '2.0.1']) {
    assert.equal(nginxChannel(version), undefined)
  }
})

test('one-click Nginx upgrades choose the highest newer Linux build on the same channel', () => {
  const stable = pkg('1.30.9')
  const packages = [pkg('1.31.9'), pkg('1.28.12'), stable, pkg('1.30.3'), pkg('1.32.0', { arch: 'arm64' }),
    pkg('1.34.0', { os: 'windows' }), pkg('nginx/1.34.0'), pkg('1.36.0-dev')]
  assert.equal(availableNginxUpgrade(packages, machine), stable)
  assert.equal(availableNginxUpgrade(packages, { ...machine, nginxVersion: 'nginx/1.29.10' }), packages[0])
  assert.equal(availableNginxUpgrade([stable, pkg('1.30.10')], machine)?.version, '1.30.10')
})

test('one-click Nginx upgrades skip downgrades, installed packages and ambiguous machines', () => {
  const packages = [pkg('1.30.9'), pkg('1.31.8')]
  for (const nginxVersion of ['nginx/1.31.9', 'nginx/1.30.9', '1.26.3', 'openresty/1.26.3', 'nginx/1.26.3-custom', '']) {
    assert.equal(availableNginxUpgrade(packages, { ...machine, nginxVersion }), undefined)
  }
  assert.equal(availableNginxUpgrade(packages, { ...machine, nginxReleaseId: '1.30.9' }), undefined)
  assert.equal(availableNginxUpgrade([pkg('1.30.9', { os: 'windows' })], { ...machine, os: 'windows' }), undefined)
})
