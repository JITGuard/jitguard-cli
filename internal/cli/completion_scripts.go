package cli

import "strings"

const bashCompletionScript = `# bash completion for jitguard
# Install: eval "$(jitguard completion bash)"

_jitguard_completion() {
  local line
  local current="${COMP_WORDS[COMP_CWORD]}"
  local -a args=()
  local i
  for ((i = 1; i < COMP_CWORD; i++)); do
    args+=("${COMP_WORDS[i]}")
  done
  args+=("--current=${current}")
  COMPREPLY=()
  while IFS= read -r line; do
    [[ -n "$line" ]] || continue
    COMPREPLY+=("$line")
  done < <(jitguard __complete "${args[@]}" 2>/dev/null)
  return 0
}

complete -F _jitguard_completion jitguard
`

const zshCompletionScript = `#compdef jitguard
# zsh completion for jitguard
# Install: jitguard completion zsh > "${fpath[1]}/_jitguard"

_jitguard() {
  local line
  local -a args results
  args=()
  if (( CURRENT > 2 )); then
    args=("${(@)words[2,$((CURRENT - 1))]}")
  fi
  args+=("--current=${words[CURRENT]:-}")
  results=()
  while IFS= read -r line; do
    [[ -n "$line" ]] || continue
    results+=("$line")
  done < <(jitguard __complete "${args[@]}" 2>/dev/null)
  if (( ${#results} == 0 )); then
    return 0
  fi
  compadd -- "${results[@]}"
  return 0
}

if [[ "${funcstack[1]:-}" == "_jitguard" ]]; then
  _jitguard "$@"
else
  compdef _jitguard jitguard
fi
`

const fishCompletionScript = `# fish completion for jitguard
# Install: jitguard completion fish > ~/.config/fish/completions/jitguard.fish

function __jitguard_complete
    set -l tokens (commandline -opc)
    set -e tokens[1]
    set -l current (commandline -ct)
    command jitguard __complete $tokens "--current=$current" 2>/dev/null
    return 0
end

complete -c jitguard -f -a '(__jitguard_complete)'
`

const powershellCompletionScript = `# PowerShell completion for jitguard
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
`

func completionScript(shell string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "bash":
		return bashCompletionScript, true
	case "zsh":
		return zshCompletionScript, true
	case "fish":
		return fishCompletionScript, true
	case "powershell":
		return powershellCompletionScript, true
	default:
		return "", false
	}
}
