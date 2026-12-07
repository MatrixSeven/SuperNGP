& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'Continue'
  $master = @MASTER@
  $node = @NODE@
  $token = @TOKEN@
  $mode = @MODE@
  $worker = '.\super-ngp\worker.exe'
  $data = '.\super-ngp\data'

  Write-Host '[1/4] 检查本机和运行权限'
  $arch = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
  if ($arch -eq 'x64') { $arch = 'amd64' }
  if ($arch -notin @('amd64', 'arm64')) { throw '本机架构暂不支持，请使用 amd64 或 arm64。' }
  if ($mode -eq 'service') {
    $principal = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
      throw '后台守护需要管理员权限。请以管理员身份打开 PowerShell 后重试。'
    }
  }

  if (Test-Path (Join-Path $data 'identity.json')) {
    if ($mode -eq 'foreground') { throw '此目录已注册。可使用 worker.exe run --data-dir .\super-ngp\data 进行前台调试。' }
    if (-not (Test-Path $worker)) { throw '此目录已注册，但 Worker 可执行文件缺失。请恢复同平台 Worker 后重试。' }
    Write-Host '[2/4] 已有 Worker，跳过下载'
    Write-Host '[3/4] 已有身份，启动前将核对是否为同一节点'
  } else {
    if ($master -notmatch '^https?://') { throw 'Master 地址必须为 HTTP 或 HTTPS。' }
    New-Item -ItemType Directory -Path .\super-ngp -Force | Out-Null
    $tmp = Join-Path (Resolve-Path .\super-ngp) ([guid]::NewGuid().ToString() + '.exe')
    Write-Host "[2/4] 下载 Windows $arch Worker（以下为实际下载进度）"
    Add-Type -AssemblyName System.Net.Http
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    $handler = [Net.Http.HttpClientHandler]::new()
    $handler.AllowAutoRedirect = $false
    $client = [Net.Http.HttpClient]::new($handler)
    $client.Timeout = [TimeSpan]::FromSeconds(20)
    $client.DefaultRequestHeaders.Authorization = [Net.Http.Headers.AuthenticationHeaderValue]::new('Bearer', $token)
    $cancel = [Threading.CancellationTokenSource]::new([TimeSpan]::FromMinutes(10))
    $resp = $stream = $out = $null
    try {
      $resp = $client.GetAsync("$master/api/bootstrap/windows/$arch", [Net.Http.HttpCompletionOption]::ResponseHeadersRead, $cancel.Token).GetAwaiter().GetResult()
      if (-not $resp.IsSuccessStatusCode) { throw "Worker 下载失败（HTTP $([int]$resp.StatusCode)）。请检查网络或重新生成接入命令。" }
      $length = $resp.Content.Headers.ContentLength
      $stream = $resp.Content.ReadAsStreamAsync().GetAwaiter().GetResult()
      $out = [IO.File]::Create($tmp)
      $buf = [byte[]]::new(65536)
      $received = 0L
      $last = -1
      while (($count = $stream.ReadAsync($buf, 0, $buf.Length, $cancel.Token).GetAwaiter().GetResult()) -gt 0) {
        $out.Write($buf, 0, $count)
        $received += $count
        if ($length -gt 0) {
          $pct = [Math]::Min(100, [int][Math]::Floor(100.0 * $received / $length))
          if ($pct -ne $last) {
            Write-Progress -Activity '下载 Worker' -Status "$pct% ($received / $length 字节)" -PercentComplete $pct
            $last = $pct
          }
        } else {
          Write-Progress -Activity '下载 Worker' -Status "已接收 $received 字节"
        }
      }
      if ($received -eq 0 -or ($length -gt 0 -and $received -ne $length)) { throw '下载不完整，请重试。' }
      $out.Dispose()
      $out = $null
      Move-Item -Force $tmp $worker
      Write-Host "[2/4] 下载完成（$received 字节）"
    } finally {
      Write-Progress -Activity '下载 Worker' -Completed
      foreach ($item in @($out, $stream, $resp, $client, $cancel)) { if ($null -ne $item) { $item.Dispose() } }
      if (Test-Path $tmp) { Remove-Item $tmp -ErrorAction SilentlyContinue }
    }
    Write-Host '[3/4] 准备 Nginx 并向 Master 注册'
    $allow = @()
    if ($master.StartsWith('http://')) { $allow += '--allow-http' }
    & $worker join --data-dir $data --master $master --token $token @allow --register-only
    if ($LASTEXITCODE -ne 0) { throw '准备 Nginx 或注册失败，请根据上方错误排查。' }
  }

  if ($mode -eq 'foreground') {
    Write-Host '[4/4] 进入前台调试，按 Ctrl+C 停止 Go Worker'
    & $worker run --data-dir $data
    if ($LASTEXITCODE -ne 0) { throw 'Worker 前台运行失败。' }
    return
  }
  Write-Host '[4/4] 安装并启动 Windows 服务，等待 Master 首次心跳'
  & $worker install-service --data-dir $data --expect-node $node --expect-master $master --wait-online=45s
  if ($LASTEXITCODE -ne 0) { throw '服务安装或心跳确认失败。请根据上方提示处理后在同一目录重跑。若原有 Worker 不识别 --wait-online，请先升级到 v1.4.1 或更新版本。' }
  Write-Host '完成：Master 已收到 Worker 心跳。退出 PowerShell 后服务仍在后台运行。'
}
