#compdef jitguard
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
