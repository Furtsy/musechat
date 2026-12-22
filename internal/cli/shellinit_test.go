package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInitSnippetsMatchCompletionShells(t *testing.T) {
	var keys []string
	for shell := range initSnippets {
		keys = append(keys, shell)
	}
	slices.Sort(keys)
	want := slices.Sorted(slices.Values(completionShells))
	if !slices.Equal(keys, want) {
		t.Fatalf("snippets %v != completion shells %v", keys, want)
	}
	for _, shell := range completionShells {
		script, err := initScript(shell)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"mf", "musechat fix --cmd-env MUSE_FIX_CMD", "--exit", "musechat"} {
			if !strings.Contains(script, want) {
				t.Errorf("%s: missing %q", shell, want)
			}
		}
		if placeholder.MatchString(script) {
			t.Errorf("%s: unreplaced placeholder", shell)
		}
		completion, _ := completionScript(shell)
		if !strings.Contains(script, completion) {
			t.Errorf("%s: tab completion not included", shell)
		}
		if !strings.Contains(completion, "init") {
			t.Errorf("%s: completion does not offer `musechat init <shell>`", shell)
		}
	}
	if _, err := initScript("tcsh"); err == nil {
		t.Fatal("unknown shell accepted")
	}
}

func TestInitCommandsAreRegistered(t *testing.T) {
	names := " " + strings.Join(commandNames(), " ") + " "
	for _, want := range []string{"export", "search", "init", "fix", "commit"} {
		if !strings.Contains(names, " "+want+" ") {
			t.Errorf("command table lacks %q", want)
		}
	}
}

// syntaxCheckers parse a snippet from stdin without running it.
var syntaxCheckers = map[string][]string{
	"bash": {"bash", "-n"},
	"zsh":  {"zsh", "-n"},
	"fish": {"fish", "--no-execute"},
	"powershell": {"powershell", "-NoProfile", "-NonInteractive", "-Command",
		`$e=$null; [void][System.Management.Automation.Language.Parser]::ParseInput([Console]::In.ReadToEnd(),[ref]$null,[ref]$e); if ($e.Count) { $e | ForEach-Object { $_.Message }; exit 1 }`},
}

func TestInitSnippetsParse(t *testing.T) {
	for _, shell := range completionShells {
		t.Run(shell, func(t *testing.T) {
			argv := syntaxCheckers[shell]
			bin, err := exec.LookPath(argv[0])
			if err != nil && shell == "powershell" {
				argv = append([]string{"pwsh"}, argv[1:]...)
				bin, err = exec.LookPath("pwsh")
			}
			if err != nil {
				t.Skipf("%s not installed; syntax not checked", shell)
			}
			script, _ := initScript(shell)
			var out bytes.Buffer
			cmd := exec.Command(bin, argv[1:]...)
			cmd.Stdin = strings.NewReader(script)
			cmd.Stdout, cmd.Stderr = &out, &out
			// Keep the shell's startup files and caches out of the real home.
			home := t.TempDir()
			cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "APPDATA="+home, "LOCALAPPDATA="+home, "XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home, "XDG_DATA_HOME="+home)
			done := make(chan error, 1)
			if err := cmd.Start(); err != nil {
				t.Skipf("%s cannot start: %v", shell, err)
			}
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("%s syntax check failed: %v\n%s", shell, err, out.String())
				}
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Errorf("%s syntax check timed out", shell)
			}
		})
	}
}

func TestSnippetsNeverPutHistoryOnArgv(t *testing.T) {
	for shell, script := range initSnippets {
		if strings.Contains(script, "--cmd ") {
			t.Errorf("%s: passes --cmd on argv", shell)
		}
		if !strings.Contains(script, "MUSE_FIX_CMD") || !strings.Contains(script, "--cmd-env MUSE_FIX_CMD") {
			t.Errorf("%s: does not pass the command through MUSE_FIX_CMD", shell)
		}
	}
}

func TestPowerShellSnippetReadsNewestHistoryEntry(t *testing.T) {
	script := initSnippets["powershell"]
	if !strings.Contains(script, "Get-History -Count 1") || strings.Contains(script, "-Count 2") {
		t.Error("the running mf is not in PowerShell history yet: read exactly the newest entry")
	}
	for _, want := range []string{"$null -eq $entry", "$entry.ExecutionStatus", "$global:LASTEXITCODE", "Remove-Item Env:\\MUSE_FIX_CMD", "finally"} {
		if !strings.Contains(script, want) {
			t.Errorf("powershell snippet lacks %q", want)
		}
	}
}

// TestBashSnippetDeliversCommandViaEnv runs the real bash snippet with stubbed
// fc and musechat to prove the text arrives intact in the environment, never in argv.
func TestBashSnippetDeliversCommandViaEnv(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || exec.Command(bash, "-c", "true").Run() != nil {
		t.Skip("bash not usable")
	}
	for _, history := range []string{`echo "a b" 'c' $HOME; --flag`, "-rf --weird", ""} {
		harness := `fc() { printf '  %s\n' "$FAKE_HISTORY"; }
musechat() { printf 'argc=%s\n' "$#"; for a in "$@"; do printf 'arg=%s\n' "$a"; done; printf 'env=[%s]\n' "$MUSE_FIX_CMD"; }
` + initSnippets["bash"] + `
(exit 3); mf --json
printf 'after=[%s]\n' "${MUSE_FIX_CMD-unset}"
`
		cmd := exec.Command(bash, "-c", harness)
		cmd.Env = append(os.Environ(), "FAKE_HISTORY="+history)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		text := strings.ReplaceAll(string(out), "\r", "")
		for _, want := range []string{"argc=6\n", "arg=fix\n", "arg=--cmd-env\n", "arg=MUSE_FIX_CMD\n", "arg=--exit\n", "arg=3\n", "env=[" + history + "]\n", "after=[unset]"} {
			if !strings.Contains(text, want) {
				t.Errorf("history %q: output lacks %q:\n%s", history, want, text)
			}
		}
		if history != "" && strings.Contains(text, "arg="+history) {
			t.Errorf("history reached argv:\n%s", text)
		}
	}
}

// TestPowerShellSnippetBehaviour runs the real snippet with a stubbed
// Get-History and musechat: newest entry, exit code, env delivery and cleanup.
func TestPowerShellSnippetBehaviour(t *testing.T) {
	ps, err := exec.LookPath("powershell")
	if err != nil {
		if ps, err = exec.LookPath("pwsh"); err != nil {
			t.Skip("PowerShell not installed")
		}
	}
	exitCmd := "cmd /c exit 3"
	if runtime.GOOS != "windows" {
		exitCmd = "sh -c 'exit 3'"
	}
	script := `$global:FakeEntry = [pscustomobject]@{ CommandLine = 'git "psuh" -x'; ExecutionStatus = 'Completed' }
function Get-History { param($Count) if ($Count -ne 1) { throw 'unexpected count' }; $global:FakeEntry }
function musechat { Write-Output ('args=' + ($args -join '|')); Write-Output ('env=[' + $env:MUSE_FIX_CMD + ']') }
` + initSnippets["powershell"] + `
` + exitCmd + `
mf
Write-Output ('after=[' + $env:MUSE_FIX_CMD + ']')
$null = $true
mf
$global:FakeEntry = $null
mf 2>&1 | ForEach-Object { Write-Output ('empty=' + $_) }
`
	path := filepath.Join(t.TempDir(), "mf.ps1")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path).CombinedOutput()
	if err != nil {
		t.Skipf("PowerShell cannot run the script: %v\n%s", err, out)
	}
	text := strings.ReplaceAll(string(out), "\r", "")
	for _, want := range []string{"args=fix|--cmd-env|MUSE_FIX_CMD|--exit|3\n", "env=[git \"psuh\" -x]\n", "after=[]\n", "args=fix|--cmd-env|MUSE_FIX_CMD|--exit|0\n", "empty="} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "no previous command") {
		t.Errorf("null history not guarded:\n%s", text)
	}
}
