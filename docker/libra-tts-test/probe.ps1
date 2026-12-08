$ErrorActionPreference = "Stop"

$body = @{
    model = "libra-tts"
    input = "Hello, this is a local streaming test. Libra should return PCM audio in multiple events. We are checking that the first audio arrives before the full response has finished synthesizing."
    voice = "nina"
    response_format = "pcm"
    stream_format = "sse"
} | ConvertTo-Json -Depth 8

$client = [System.Net.Http.HttpClient]::new()
$request = [System.Net.Http.HttpRequestMessage]::new(
    [System.Net.Http.HttpMethod]::Post,
    "http://127.0.0.1:8090/v1/audio/speech"
)
$request.Content = [System.Net.Http.StringContent]::new(
    $body,
    [System.Text.Encoding]::UTF8,
    "application/json"
)

$timer = [System.Diagnostics.Stopwatch]::StartNew()
$response = $client.SendAsync(
    $request,
    [System.Net.Http.HttpCompletionOption]::ResponseHeadersRead
).GetAwaiter().GetResult()
[void]$response.EnsureSuccessStatusCode()
$reader = [System.IO.StreamReader]::new(
    $response.Content.ReadAsStream()
)

$chunkCount = 0
$pcmBytes = 0
$firstAudioMs = $null
$chunkTimings = [System.Collections.Generic.List[object]]::new()

while ($null -ne ($line = $reader.ReadLine())) {
    if (-not $line.StartsWith("data: ")) {
        continue
    }

    $data = $line.Substring(6)
    if ($data -eq "[DONE]") {
        continue
    }

    $event = $data | ConvertFrom-Json
    if ($event.type -eq "error") {
        throw "TTS stream error: $($event.error.message)"
    }
    if ($event.type -ne "speech.audio.delta") {
        continue
    }

    if ($null -eq $firstAudioMs) {
        $firstAudioMs = [math]::Round($timer.Elapsed.TotalMilliseconds)
    }
    $chunkBytes = [Convert]::FromBase64String($event.audio).Length
    $chunkCount++
    $pcmBytes += $chunkBytes
    $chunkTimings.Add([pscustomobject]@{
        AtMs = [math]::Round($timer.Elapsed.TotalMilliseconds)
        AudioMs = [math]::Round($chunkBytes / (24000 * 2) * 1000)
    })
}

$totalMs = [math]::Round($timer.Elapsed.TotalMilliseconds)
$reader.Dispose()
$response.Dispose()
$request.Dispose()
$client.Dispose()

if ($chunkCount -lt 2 -or $null -eq $firstAudioMs -or $firstAudioMs -ge $totalMs) {
    throw "Expected multiple audio chunks before completion; got $chunkCount chunks, first=$firstAudioMs ms, total=$totalMs ms."
}

$audioMs = [math]::Round($pcmBytes / (24000 * 2) * 1000)
$rtf = [math]::Round($totalMs / $audioMs, 2)
Write-Host "PASS: received $chunkCount PCM chunks (24 kHz mono, $pcmBytes bytes / about ${audioMs} ms audio)"
Write-Host "First audio: ${firstAudioMs} ms; full response: ${totalMs} ms; RTF: ${rtf}x (<=1.0 keeps up with playback)"
$chunkTimings | Format-Table -AutoSize
