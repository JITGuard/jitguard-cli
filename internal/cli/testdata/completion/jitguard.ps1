# PowerShell completion for jitguard
# Install: add "jitguard completion powershell | Out-String | Invoke-Expression" to $PROFILE.

Register-ArgumentCompleter -Native -CommandName jitguard -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)

    $completeArgs = @()
    $elements = @($commandAst.CommandElements)
    for ($i = 1; $i -lt $elements.Count; $i++) {
        $element = $elements[$i]
        if ($element.Extent.EndOffset -ge $cursorPosition) {
            break
        }
        if ($element -is [System.Management.Automation.Language.StringConstantExpressionAst]) {
            $completeArgs += $element.Value
        } else {
            $completeArgs += $element.Extent.Text
        }
    }
    $completeArgs += "--current=$wordToComplete"

    $results = @()
    try {
        $results = @(& jitguard __complete @completeArgs 2>$null)
    } catch {
        return
    }
    foreach ($result in $results) {
        if ([string]::IsNullOrEmpty($result)) {
            continue
        }
        [System.Management.Automation.CompletionResult]::new($result, $result, 'ParameterValue', $result)
    }
}
