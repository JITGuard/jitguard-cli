# PowerShell completion for jitguard
# Requires PowerShell 6 or later (pwsh); Windows PowerShell 5.1 has no native argument completer support.
# Install: add "jitguard completion powershell | Out-String | Invoke-Expression" to $PROFILE.

function __jitguard_unquote {
    param([string]$Value)
    if ($Value.Length -ge 2) {
        $first = $Value[0]
        $last = $Value[$Value.Length - 1]
        if (($first -eq "'" -and $last -eq "'") -or ($first -eq '"' -and $last -eq '"')) {
            return $Value.Substring(1, $Value.Length - 2)
        }
    }
    return $Value
}

function __jitguard_complete {
    param($wordToComplete, $commandAst, $cursorPosition)

    $completeArgs = @()
    $elements = @($commandAst.CommandElements)
    for ($i = 1; $i -lt $elements.Count; $i++) {
        $element = $elements[$i]
        if ($element.Extent.EndOffset -ge $cursorPosition) {
            break
        }
        $isString = ($element -is [System.Management.Automation.Language.StringConstantExpressionAst]) -or ($element -is [System.Management.Automation.Language.ExpandableStringExpressionAst])
        if ($isString) {
            $completeArgs += [string]$element.Value
        } else {
            $completeArgs += __jitguard_unquote -Value ([string]$element.Extent.Text)
        }
    }
    $current = __jitguard_unquote -Value ([string]$wordToComplete)
    $completeArgs += "--current=$current"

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

if ($PSVersionTable.PSVersion.Major -ge 6) {
    Register-ArgumentCompleter -Native -CommandName jitguard -ScriptBlock {
        param($wordToComplete, $commandAst, $cursorPosition)
        __jitguard_complete $wordToComplete $commandAst $cursorPosition
    }
} else {
    Write-Warning ("jitguard shell completion requires PowerShell 6 or later (pwsh); " +
        "Windows PowerShell " + $PSVersionTable.PSVersion + " does not support native argument completers. " +
        'Install PowerShell 7 from https://aka.ms/powershell and add this line to $PROFILE.')
}
