# bash completion for jitguard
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
