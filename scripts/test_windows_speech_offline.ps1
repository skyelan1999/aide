# Check installed Chinese dictation with a synthetic WAV. No microphone is opened.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Speech
$wave = Join-Path ([IO.Path]::GetTempPath()) ('aide-offline-speech-' + [guid]::NewGuid().ToString('N') + '.wav')
$synth = [System.Speech.Synthesis.SpeechSynthesizer]::new()
$recognizer = $null
try {
    $voice = $synth.GetInstalledVoices() | Where-Object { $_.Enabled -and $_.VoiceInfo.Culture.Name -eq 'zh-CN' } | Select-Object -First 1
    $info = [System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers() | Where-Object { $_.Culture.Name -eq 'zh-CN' } | Select-Object -First 1
    if (!$voice -or !$info) { Write-Output 'NOT_RUN: local zh-CN voice or recognizer unavailable'; exit 77 }
    $synth.SelectVoice($voice.VoiceInfo.Name)
    $synth.SetOutputToWaveFile($wave)
    $synth.Speak('请打开项目文件并检查测试结果。')
    $synth.SetOutputToNull()
    $recognizer = [System.Speech.Recognition.SpeechRecognitionEngine]::new($info)
    $recognizer.LoadGrammar([System.Speech.Recognition.DictationGrammar]::new())
    $recognizer.SetInputToWaveFile($wave)
    $result = $recognizer.Recognize([TimeSpan]::FromSeconds(20))
    $recognizedWords = @('项目', '文件', '检查', '测试') | Where-Object { $result -and $result.Text.Contains($_) }
    if (!$result -or @($recognizedWords).Count -lt 2) { throw 'Synthetic Chinese dictation did not recognize the expected words' }
    [pscustomobject]@{status='pass'; culture=$info.Culture.Name; recognizer=$info.Name; text=$result.Text; confidence=$result.Confidence; input='synthetic WAV, no microphone'} | ConvertTo-Json -Compress
} finally {
    if ($recognizer) { $recognizer.Dispose() }
    $synth.Dispose()
    if (Test-Path -LiteralPath $wave) { Remove-Item -LiteralPath $wave -Force }
}
