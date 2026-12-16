package main

// zshInit is the zsh integration: eval "$(j init zsh)".
//
// The chpwd hook appends $PWD to the history file with a builtin: no process
// starts on cd. j compacts the file when it reads it.
// Optional hooks: functions j-before-pick and j-after-pick run around the
// picker (for example to tell the terminal that a picker runs).
const zshInit = `# j: jump to a recent directory (https://github.com/pchampio/j)
typeset -g _J_DATA=${J_DATA:-${XDG_DATA_HOME:-$HOME/.local/share}/j/dirs}
[[ -d ${_J_DATA:h} ]] || mkdir -p -- ${_J_DATA:h}
function _j_chpwd {
  [[ $PWD == *$'\n'* ]] || print -r -- "$PWD" >>| $_J_DATA
}
autoload -Uz add-zsh-hook
add-zsh-hook chpwd _j_chpwd
function j {
  case $1 in
    -h|--help|-v|--version|-p|--purge|add|init) command j "$@"; return ;;
  esac
  (( $+functions[j-before-pick] )) && j-before-pick
  local dir
  dir=$(command j "$@")
  local code=$?
  (( $+functions[j-after-pick] )) && j-after-pick
  (( code == 0 )) && [[ -n $dir ]] && builtin cd -- "$dir"
  return $code
}
compdef -d j 2>/dev/null
`
