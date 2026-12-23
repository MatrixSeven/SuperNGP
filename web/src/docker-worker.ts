import type { Join } from './models'

const detectArch = `case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo '仅支持 Linux AMD64 或 ARM64' >&2; exit 1 ;;
esac`
const image = 'matrixseven/superngp:latest-$arch'
const compose = 'docker compose -f compose.worker.yaml'
export type DockerMode = 'run' | 'compose'

function dockerRun(master?: string) {
  return [
    'docker run -d --name superngp-worker --restart unless-stopped',
    '--network host -v "$PWD/worker-data:/data"',
    ...(master ? [`-e NGP_MASTER='${master}'`] : []),
    '-e NGP_JOIN_TOKEN_FILE=/data/join-token',
    image + ' worker',
  ].join(' \\\n  ')
}

export function dockerJoin(info: Join, mode: DockerMode | 'rejoin'): string {
  const { token, master } = info
  if (!token || !master || !/^[\w-]+$/.test(token)) return ''
  const writeToken = `printf '%s\\n' '${token}' > worker-data/${mode === 'rejoin' ? 'rejoin-token' : 'join-token'}`
  if (mode === 'rejoin') return `(umask 077 && ${writeToken} && docker restart superngp-worker)`
  if (!/^https:\/\/[\w.\-:\[\]]+\/?$/.test(master) &&
    !/^http:\/\/(?:localhost|127(?:\.\d{1,3}){3}|\[::1\])(?::\d+)?\/?$/i.test(master)) return ''
  const start = mode === 'run' ? dockerRun(master) : `set -C
cat > compose.worker.yaml <<YAML
services:
  worker:
    image: ${image}
    command: ["worker"]
    container_name: superngp-worker
    restart: unless-stopped
    network_mode: host
    volumes:
      - ./worker-data:/data
    environment:
      NGP_MASTER: '${master}'
      NGP_JOIN_TOKEN_FILE: /data/join-token
YAML
${compose} up -d worker`
  return `(
set -e
${detectArch}
umask 077
mkdir -p worker-data
${writeToken}
${start}
)`
}

export function dockerUpgrade(mode: DockerMode) {
  if (mode === 'compose') return `${compose} pull worker && ${compose} up -d worker`
  return `(
${detectArch}
test "$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Source}}{{end}}{{end}}' superngp-worker)" = "$PWD/worker-data" &&
docker pull ${image} &&
docker stop superngp-worker &&
docker rm superngp-worker &&
${dockerRun()}
)`
}
