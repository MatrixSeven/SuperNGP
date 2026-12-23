import assert from 'node:assert/strict'
import test from 'node:test'
import { dockerJoin, dockerUpgrade } from '../src/docker-worker.ts'
import { availableUpgrade, availableNginxUpgrade } from '../src/release-version.ts'

const info = { master: 'https://console.example.test', token: 'test_token' }

test('Docker Run and Compose consume a token file without storing credentials in the container configuration', () => {
  for (const mode of ['run', 'compose']) {
    const script = dockerJoin(info, mode)
    assert.match(script, /umask 077/)
    assert.match(script, /'test_token' > worker-data\/join-token/)
    assert.equal(script.split(info.token).length, 2)
    assert.match(script, /NGP_JOIN_TOKEN_FILE(?:=|: )\/data\/join-token/)
    assert.match(script, /worker-data:\/data/)
    assert.ok(script.includes(info.master))
    assert.doesNotMatch(script, /docker\.sock|--privileged|--platform/)
  }
  assert.match(dockerJoin(info, 'rejoin'), /worker-data\/rejoin-token && docker restart/)
  assert.match(dockerUpgrade('run'), /docker pull .* &&\ndocker stop/)
  assert.match(dockerUpgrade('compose'), /compose.worker.yaml pull worker/)
})

test('Docker join requires HTTPS for remote endpoints and refuses shell input', () => {
  for (const master of ['http://remote.example.test', "https://test'$(cmd)", 'https://a\ncmd']) {
    assert.equal(dockerJoin({ ...info, master }, 'run'), '')
  }
  assert.equal(dockerJoin({ ...info, token: "'$(cmd)" }, 'compose'), '')
  assert.ok(dockerJoin({ ...info, master: 'http://127.0.0.1:8080' }, 'run'))
})

test('Docker Workers skip binary upgrades but select Nginx and OpenResty for their own CPU', () => {
  const versions = ['2.3.0', '1.30.9', 'openresty-1.31.9.3']
  const packages = ['arm64', 'amd64'].flatMap(arch => versions.map(version => ({ id: arch + version, os: 'linux', arch, version })))
  for (const arch of ['amd64', 'arm64']) {
    const node = { os: 'linux', arch, version: '2.2.0', capabilities: ['docker', 'openresty-runtime'] }
    assert.equal(availableUpgrade(packages, node), undefined)
    assert.equal(availableUpgrade(packages, { ...node, capabilities: [] })?.version, '2.3.0')
    assert.equal(availableNginxUpgrade(packages, { ...node, nginxVersion: 'nginx/1.30.8' })?.id, arch + versions[1])
    assert.equal(availableNginxUpgrade(packages, { ...node, nginxVersion: 'openresty/1.31.9.2' })?.id, arch + versions[2])
  }
})
