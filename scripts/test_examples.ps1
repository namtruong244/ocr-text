param(
    [ValidateSet("bench", "go-test", "server")]
    [string]$Mode = "bench",
    [string]$ExamplesDir = "example",
    [string]$ServerUrl = "http://127.0.0.1:8080",
    [string]$ApiKey = "",
    [string]$Lang = "",
    [string]$PSM = "",
    [string]$OcrMode = "",
    [switch]$Json,
    [switch]$Strict
)

$ErrorActionPreference = "Stop"
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch {}

$ProjectRoot = Split-Path -Parent $PSScriptRoot
Set-Location $ProjectRoot

if (-not [System.IO.Path]::IsPathRooted($ExamplesDir)) {
    $ExamplesDir = Join-Path $ProjectRoot $ExamplesDir
}
$ExamplesDir = (Resolve-Path -LiteralPath $ExamplesDir).Path
$LabelsPath = Join-Path $ExamplesDir "labels.json"
if (-not (Test-Path -LiteralPath $LabelsPath)) {
    throw "Không tìm thấy file nhãn: $LabelsPath"
}

$Labels = Get-Content -LiteralPath $LabelsPath -Raw -Encoding UTF8 | ConvertFrom-Json
$ImageNames = @($Labels.PSObject.Properties.Name | Sort-Object)

function Normalize-Text([string]$s) {
    if ($null -eq $s) { return "" }
    return (($s.ToLowerInvariant() -replace '\s+', ' ').Trim())
}

function Get-Levenshtein([string]$a, [string]$b) {
    if ($null -eq $a) { $a = "" }
    if ($null -eq $b) { $b = "" }
    $ra = $a.ToCharArray()
    $rb = $b.ToCharArray()
    $n = $ra.Length
    $m = $rb.Length
    if ($n -eq 0) { return $m }
    if ($m -eq 0) { return $n }

    $prev = New-Object int[] ($m + 1)
    $curr = New-Object int[] ($m + 1)
    for ($j = 0; $j -le $m; $j++) { $prev[$j] = $j }
    for ($i = 1; $i -le $n; $i++) {
        $curr[0] = $i
        for ($j = 1; $j -le $m; $j++) {
            $cost = 1
            if ($ra[$i - 1] -eq $rb[$j - 1]) { $cost = 0 }
            $del = $prev[$j] + 1
            $ins = $curr[$j - 1] + 1
            $sub = $prev[$j - 1] + $cost
            $min = $del
            if ($ins -lt $min) { $min = $ins }
            if ($sub -lt $min) { $min = $sub }
            $curr[$j] = $min
        }
        $tmp = $prev; $prev = $curr; $curr = $tmp
    }
    return $prev[$m]
}

if ($Mode -eq "bench") {
    $goArgs = @("run", "./cmd/ocr-bench", "-examples", $ExamplesDir, "-labels", $LabelsPath)
    if ($Lang -ne "") { $goArgs += @("-lang", $Lang) }
    if ($PSM -ne "") { $goArgs += @("-psm", $PSM) }
    if ($OcrMode -ne "") { $goArgs += @("-mode", $OcrMode) }
    if ($Json) { $goArgs += "-json" }
    if ($Strict) { $goArgs += @("-min-exact", [string]$ImageNames.Count) }
    & go @goArgs
    exit $LASTEXITCODE
}

if ($Mode -eq "go-test") {
    if ($Strict) { $env:OCR_BENCH_STRICT = "1" } else { Remove-Item Env:OCR_BENCH_STRICT -ErrorAction SilentlyContinue }
    & go test ./internal/ocr -run "^TestExamples" -v
    $code = $LASTEXITCODE
    Remove-Item Env:OCR_BENCH_STRICT -ErrorAction SilentlyContinue
    exit $code
}

# Mode "server": gọi server local (hoặc Function URL) đang chạy sẵn.
$baseUrl = $ServerUrl.TrimEnd("/")
try {
    Invoke-RestMethod -Method Get -Uri ($baseUrl + "/health") -TimeoutSec 5 | Out-Null
} catch {
    Write-Error "Không kết nối được server tại $baseUrl ($($_.Exception.Message)). Hãy chạy 'go run ./cmd/ocr-lambda' trước."
    exit 1
}

$rows = @()
$transportErrors = 0
foreach ($name in $ImageNames) {
    $expected = Normalize-Text ([string]$Labels.$name)
    $file = Join-Path $ExamplesDir $name
    $uri = $baseUrl + "/api/v1/ocr"
    $query = @()
    if ($Lang -ne "") { $query += "lang=" + [uri]::EscapeDataString($Lang) }
    if ($PSM -ne "") { $query += "psm=" + [uri]::EscapeDataString($PSM) }
    if ($OcrMode -ne "") { $query += "mode=" + [uri]::EscapeDataString($OcrMode) }
    if ($query.Count -gt 0) { $uri += "?" + ($query -join "&") }

    $headers = @{}
    if ($ApiKey -ne "") { $headers["X-API-Key"] = $ApiKey }

    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    try {
        $resp = Invoke-RestMethod -Method Post -Uri $uri -InFile $file -ContentType "image/png" -Headers $headers -TimeoutSec 30
        $sw.Stop()
        $normalized = Normalize-Text ([string]$resp.full_text)
        $distance = Get-Levenshtein $expected $normalized
        $denom = [Math]::Max(1, $expected.Length)
        $cer = $distance / $denom
        $rows += [pscustomobject]@{
            File    = $name
            Exact   = ($normalized -eq $expected)
            Dist    = $distance
            CER     = [Math]::Round($cer, 4)
            Latency = [Math]::Round($sw.Elapsed.TotalMilliseconds, 2)
            Expected = $expected
            Got     = $(if ($normalized -eq "") { "(rỗng)" } else { $normalized })
        }
    } catch {
        $sw.Stop()
        $transportErrors++
        $rows += [pscustomobject]@{
            File     = $name
            Exact    = $false
            Dist     = $expected.Length
            CER      = 1.0
            Latency  = [Math]::Round($sw.Elapsed.TotalMilliseconds, 2)
            Expected = $expected
            Got      = "[LỖI] " + $_.Exception.Message
        }
    }
}

Write-Host "== Benchmark ảnh mẫu OCR (server: $baseUrl) ==" -ForegroundColor Cyan
$rows | Format-Table -AutoSize | Out-String | Write-Host

$total = $rows.Count
$exact = @($rows | Where-Object { $_.Exact }).Count
$avgCer = if ($total -gt 0) { ($rows | Measure-Object -Property CER -Average).Average } else { 0 }
$avgLat = if ($total -gt 0) { ($rows | Measure-Object -Property Latency -Average).Average } else { 0 }
$rate = if ($total -gt 0) { 100.0 * $exact / $total } else { 0 }
Write-Host ("Tổng kết: Exact {0}/{1} ({2:N2}%) | Avg CER {3:N4} | Avg Latency {4:N2} ms" -f $exact, $total, $rate, $avgCer, $avgLat)

if ($transportErrors -gt 0) { exit 1 }
if ($Strict -and $exact -lt $total) { exit 1 }
exit 0
