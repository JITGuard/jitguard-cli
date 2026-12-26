package cli

import "strings"

const bashCompletionScript = `# bash completion for jitguard
# Install: eval "$(jitguard completion bash)" in ~/.bashrc (no bash-completion required)

_jitguard_completion() {
  local compiled="${COMP_LINE:0:COMP_POINT}"
  local -a words
  local word=""
  local quote=""
  local escaped=0
  local started=0
  local i c
  for ((i = 0; i < ${#compiled}; i++)); do
    c="${compiled:i:1}"
    if (( escaped )); then
      word+="$c"
      escaped=0
      continue
    fi
    if [[ -n "$quote" ]]; then
      if [[ "$c" == "$quote" ]]; then
        quote=""
      elif [[ "$quote" == '"' && "$c" == '\' ]]; then
        escaped=1
      else
        word+="$c"
      fi
      continue
    fi
    case "$c" in
      '\')
        escaped=1
        started=1
        ;;
      "'"|'"')
        quote="$c"
        started=1
        ;;
      ' '|$'\t'|$'\n')
        if (( started )); then
          words+=("$word")
          word=""
          started=0
        fi
        ;;
      *)
        word+="$c"
        started=1
        ;;
    esac
  done
  if (( escaped )); then
    word+='\'
    started=1
  fi
  local current=""
  if (( started )); then
    current="$word"
  fi
  local -a args
  if (( ${#words[@]} > 1 )); then
    args=("${words[@]:1}")
  fi
  args+=("--current=${current}")
  COMPREPLY=()
  local line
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
# Install: jitguard completion zsh > ~/.zsh/completions/_jitguard with ~/.zsh/completions on $fpath before compinit,
# or eval "$(jitguard completion zsh)" in ~/.zshrc after compinit.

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
    command jitguard __complete "$tokens" "--current=$current" 2>/dev/null
    return 0
end

complete -c jitguard -f -a '(__jitguard_complete)'
`

const powershellCompletionScript = `# PowerShell completion for jitguard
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
`

type completionShell struct {
	name   string
	script string
}

var completionShells = []completionShell{
	{name: "bash", script: bashCompletionScript},
	{name: "zsh", script: zshCompletionScript},
	{name: "fish", script: fishCompletionScript},
	{name: "powershell", script: powershellCompletionScript},
}

func completionShellNames() []string {
	names := make([]string, 0, len(completionShells))
	for _, shell := range completionShells {
		names = append(names, shell.name)
	}
	return names
}

func completionScript(shell string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(shell))
	for _, candidate := range completionShells {
		if candidate.name == normalized {
			return candidate.script, true
		}
	}
	return "", false
}
