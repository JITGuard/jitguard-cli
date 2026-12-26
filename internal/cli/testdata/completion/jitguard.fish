# fish completion for jitguard
# Install: jitguard completion fish > ~/.config/fish/completions/jitguard.fish

function __jitguard_complete
    set -l tokens (commandline -opc)
    set -e tokens[1]
    set -l current (commandline -ct)
    command jitguard __complete "$tokens" "--current=$current" 2>/dev/null
    return 0
end

complete -c jitguard -f -a '(__jitguard_complete)'
