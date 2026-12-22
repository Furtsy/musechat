package cli

import "strings"

// initSnippets define `mf` per shell: it re-runs nothing, it only hands the
// previous command and its exit status to `musechat fix`. The command text travels
// in the MUSE_FIX_CMD environment variable (set for that one call only), never
// on argv, so quoting, a leading "-" or an empty value cannot change the
// arguments. Keys must equal completionShells; a test enforces it.
var initSnippets = map[string]string{
	"bash": `# musechat shell integration: eval "$(musechat init bash)"
mf() {
  local _mf_status=$?
  local _mf_cmd
  _mf_cmd=$(fc -ln -2 -2 2>/dev/null | sed 's/^[[:space:]]*//')
  MUSE_FIX_CMD=$_mf_cmd musechat fix --cmd-env MUSE_FIX_CMD --exit "$_mf_status" "$@"
}
`,
	"zsh": `# musechat shell integration: eval "$(musechat init zsh)"
mf() {
  local _mf_status=$?
  local _mf_cmd=${history[$((HISTCMD-1))]}
  MUSE_FIX_CMD=$_mf_cmd musechat fix --cmd-env MUSE_FIX_CMD --exit "$_mf_status" "$@"
}
`,
	"fish": `# musechat shell integration: musechat init fish | source
function mf
    set -l _mf_status $status
    set -l _mf_cmd $history[1]
    if string match -qr '^mf( |$)' -- $_mf_cmd
        set _mf_cmd $history[2]
    end
    set -lx MUSE_FIX_CMD "$_mf_cmd"
    musechat fix --cmd-env MUSE_FIX_CMD --exit $_mf_status $argv
end
`,
	// PowerShell adds a command to its history only after it finishes, so the
	// running mf is not in the history yet: the newest entry is the command to
	// explain.
	"powershell": `# musechat shell integration: musechat init powershell | Out-String | Invoke-Expression
function mf {
    $ok = $?
    $native = $global:LASTEXITCODE
    $entry = Get-History -Count 1
    if ($null -eq $entry) {
        Write-Error 'mf: no previous command in history'
        return
    }
    $code = 0
    if ($entry.ExecutionStatus -eq 'Failed') { $code = 1 }
    elseif (-not $ok) { if ($native) { $code = $native } else { $code = 1 } }
    $env:MUSE_FIX_CMD = $entry.CommandLine
    try { musechat fix --cmd-env MUSE_FIX_CMD --exit $code @args }
    finally { Remove-Item Env:\MUSE_FIX_CMD -ErrorAction SilentlyContinue }
}
`,
}

// initScript returns the integration snippet for shell followed by its tab
// completion.
func initScript(shell string) (string, error) {
	snippet, ok := initSnippets[shell]
	if !ok {
		return "", usagef("usage: musechat init <%s>", strings.Join(completionShells, "|"))
	}
	completion, err := completionScript(shell)
	if err != nil {
		return "", err
	}
	return snippet + "\n" + completion, nil
}
