# bash completion for jitguard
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
