package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// accountSubcommands are the arguments accountCommand accepts after `account`.
var accountSubcommands = []string{"list", "current", "add", "switch", "remove", "delete"}

// configSubcommands are the arguments configCommandWith accepts after `config`.
var configSubcommands = []string{"show", "init", "file", "path"}

// skillSubcommands are the arguments skillCommand accepts after `skill`.
var skillSubcommands = []string{"print", "install", "path"}

var completionShells = []string{"bash", "zsh", "fish", "powershell"}

var shortFlags = []string{"-h", "-v", "-n", "-r", "-c"}

// fileFlags are the value flags that take a path; completion offers files for them.
var fileFlags = []string{"state-dir", "cookies-file", "output-file", "out", "dir", "file", "api-key-file"}

// chatTargetCommands take a chat number or id as their first argument.
var chatTargetCommands = []string{"open", "rename", "pin", "unpin", "archive", "unarchive", "delete"}

// chatValueFlags take a chat id as their value.
var chatValueFlags = []string{"session", "chat"}

const bashTemplate = `# bash completion for musechat: eval "$(musechat completion bash)"
# (macOS ships bash 3.2, where "source <(...)" does not work; use eval.)
_musechat_chats() { command musechat __complete-chats 2>/dev/null | cut -f1; }
_musechat() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  local prev=""
  if [[ $COMP_CWORD -gt 0 ]]; then prev="${COMP_WORDS[COMP_CWORD-1]}"; fi
  case "$prev" in
    @FILEFLAGS@) COMPREPLY=(); return 0 ;;
    @CHATFLAGS@) COMPREPLY=($(compgen -W "$(_musechat_chats)" -- "$cur")); return 0 ;;
  esac
  if [[ "$cur" == -* ]]; then
    COMPREPLY=($(compgen -W "@FLAGS@" -- "$cur"))
  elif [[ $COMP_CWORD -eq 1 ]]; then
    COMPREPLY=($(compgen -W "@COMMANDS@" -- "$cur"))
  elif [[ $COMP_CWORD -eq 2 ]]; then
    case "${COMP_WORDS[1]}" in
      account|accounts) COMPREPLY=($(compgen -W "@ACCOUNTS@" -- "$cur")) ;;
      completion|init) COMPREPLY=($(compgen -W "@SHELLS@" -- "$cur")) ;;
      config) COMPREPLY=($(compgen -W "@CONFIG@" -- "$cur")) ;;
      skill) COMPREPLY=($(compgen -W "@SKILL@" -- "$cur")) ;;
      help) COMPREPLY=($(compgen -W "@COMMANDS@" -- "$cur")) ;;
      @CHATCMDS@) COMPREPLY=($(compgen -W "$(_musechat_chats)" -- "$cur")) ;;
    esac
  fi
}
complete -o default -F _musechat musechat
`

const zshTemplate = `# zsh completion for musechat: source <(musechat completion zsh)
_musechat_chats() {
  local -a items
  local line
  for line in ${(f)"$(command musechat __complete-chats 2>/dev/null)"}; do
    items+=("${${line%%$'\t'*}//:/\\:}:${line#*$'\t'}")
  done
  (( ${#items} )) && _describe -t chats 'chat' items
}
_musechat() {
  local -a commands flags
  commands=(@COMMANDS@)
  flags=(@FLAGS@)
  if [[ $words[CURRENT-1] == (@FILEFLAGS@) ]]; then
    _files
  elif [[ $words[CURRENT-1] == (@CHATFLAGS@) ]]; then
    _musechat_chats
  elif [[ $words[CURRENT] == -* ]]; then
    compadd -- $flags
  elif (( CURRENT == 2 )); then
    compadd -- $commands
  elif (( CURRENT == 3 )); then
    case $words[2] in
      account|accounts) compadd -- @ACCOUNTS@ ;;
      completion|init) compadd -- @SHELLS@ ;;
      config) compadd -- @CONFIG@ ;;
      skill) compadd -- @SKILL@ ;;
      help) compadd -- @COMMANDS@ ;;
      @CHATCMDS@) _musechat_chats ;;
    esac
  fi
}
(( $+functions[compdef] )) || { autoload -Uz compinit && compinit; }
compdef _musechat musechat
`

const fishTemplate = `# fish completion for musechat: musechat completion fish | source
complete -c musechat -f
complete -c musechat -n '__fish_use_subcommand' -a '@COMMANDS@'
complete -c musechat -n '__fish_seen_subcommand_from account accounts' -a '@ACCOUNTS@'
complete -c musechat -n '__fish_seen_subcommand_from completion init' -a '@SHELLS@'
complete -c musechat -n '__fish_seen_subcommand_from config' -a '@CONFIG@'
complete -c musechat -n '__fish_seen_subcommand_from skill' -a '@SKILL@'
complete -c musechat -n '__fish_seen_subcommand_from help' -a '@COMMANDS@'
complete -c musechat -n '__fish_seen_subcommand_from @CHATCMDSFISH@; and test (count (commandline -opc)) -eq 2' -a '(musechat __complete-chats 2>/dev/null)'
@FISHFLAGS@`

const powershellTemplate = `# PowerShell completion for musechat: musechat completion powershell | Out-String | Invoke-Expression
Register-ArgumentCompleter -Native -CommandName musechat -ScriptBlock {
  param($wordToComplete, $commandAst, $cursorPosition)
  $words = @($commandAst.CommandElements | ForEach-Object { $_.ToString() })
  $done = $words.Count
  if ($wordToComplete) { $done-- }
  $candidates = @()
  if ($wordToComplete -like '-*') {
    $candidates = '@FLAGS@'.Split(' ')
  } elseif ($done -eq 1) {
    $candidates = '@COMMANDS@'.Split(' ')
  } elseif ($done -eq 2) {
    switch ($words[1]) {
      { $_ -in 'account', 'accounts' } { $candidates = '@ACCOUNTS@'.Split(' ') }
      { $_ -in 'completion', 'init' } { $candidates = '@SHELLS@'.Split(' ') }
      'config' { $candidates = '@CONFIG@'.Split(' ') }
      'skill' { $candidates = '@SKILL@'.Split(' ') }
      'help' { $candidates = '@COMMANDS@'.Split(' ') }
    }
  }
  $candidates | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
    [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
  }
}
`

// commandNames lists every top-level command, derived from the dispatch table
// so completion cannot drift from it.
func commandNames() []string {
	var names []string
	for name := range commandTable() {
		if !strings.HasPrefix(name, "__") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// flagNames lists every long and short flag the parser accepts.
func flagNames() []string {
	var names []string
	for _, set := range []map[string]bool{valueFlags, boolFlags} {
		for name := range set {
			names = append(names, "--"+name)
		}
	}
	slices.Sort(names)
	return append(names, shortFlags...)
}

func fishFlags() string {
	var b strings.Builder
	for _, name := range flagNames() {
		switch {
		case strings.HasPrefix(name, "--"):
			arg := ""
			switch {
			case slices.Contains(fileFlags, name[2:]):
				arg = " -rF"
			case slices.Contains(chatValueFlags, name[2:]):
				arg = " -r -f -a '(musechat __complete-chats 2>/dev/null)'"
			case valueFlags[name[2:]]:
				arg = " -r"
			}
			fmt.Fprintf(&b, "complete -c musechat -l %s%s\n", name[2:], arg)
		default:
			fmt.Fprintf(&b, "complete -c musechat -s %s\n", name[1:])
		}
	}
	return b.String()
}

func completionScript(shell string) (string, error) {
	templates := map[string]string{"bash": bashTemplate, "zsh": zshTemplate, "fish": fishTemplate, "powershell": powershellTemplate}
	template, ok := templates[shell]
	if !ok {
		return "", usagef("usage: musechat completion <%s>", strings.Join(completionShells, "|"))
	}
	flags := strings.Join(flagNames(), " ")
	return strings.NewReplacer(
		"@COMMANDS@", strings.Join(commandNames(), " "),
		"@ACCOUNTS@", strings.Join(accountSubcommands, " "),
		"@CONFIG@", strings.Join(configSubcommands, " "),
		"@SKILL@", strings.Join(skillSubcommands, " "),
		"@SHELLS@", strings.Join(completionShells, " "),
		"@FLAGS@", flags,
		"@FILEFLAGS@", "--"+strings.Join(fileFlags, "|--"),
		"@FISHFLAGS@", fishFlags(),
		"@CHATFLAGS@", "--"+strings.Join(chatValueFlags, "|--"),
		"@CHATCMDS@", strings.Join(chatTargetCommands, "|"),
		"@CHATCMDSFISH@", strings.Join(chatTargetCommands, " "),
	).Replace(template), nil
}

// printShellScript prints the script build returns for the shell named by the
// first argument.
func printShellScript(rest []string, build func(shell string) (string, error)) error {
	shell := ""
	if len(rest) > 0 {
		shell = rest[0]
	}
	script, err := build(shell)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(os.Stdout, script)
	return err
}
