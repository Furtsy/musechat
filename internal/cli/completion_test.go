package cli

import (
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var placeholder = regexp.MustCompile(`@[A-Z_]+@`)

func TestCompletionScriptsMentionEverything(t *testing.T) {
	for _, shell := range completionShells {
		script, err := completionScript(shell)
		if err != nil || strings.TrimSpace(script) == "" {
			t.Fatalf("%s: empty script or error %v", shell, err)
		}
		if placeholder.MatchString(script) {
			t.Errorf("%s: unreplaced placeholder", shell)
		}
		for _, name := range commandNames() {
			if !strings.Contains(script, name) {
				t.Errorf("%s: missing command %q", shell, name)
			}
		}
		for _, name := range append(append(append(append([]string{}, accountSubcommands...), configSubcommands...), skillSubcommands...), "--json", "--raw", "--state-dir", "-r") {
			if !strings.Contains(script, strings.TrimLeft(name, "-")) {
				t.Errorf("%s: missing %q", shell, name)
			}
		}
	}
}

func TestCompletionCoversConfigSubcommands(t *testing.T) {
	for _, shell := range completionShells {
		script, err := completionScript(shell)
		if err != nil {
			t.Fatal(err)
		}
		for _, sub := range []string{"show", "init", "file", "path"} {
			if !slices.Contains(configSubcommands, sub) {
				t.Errorf("configSubcommands lacks %q", sub)
			}
			if !strings.Contains(script, sub) {
				t.Errorf("%s completion lacks config subcommand %q", shell, sub)
			}
		}
	}
}

func TestCompletionCoversNewCommands(t *testing.T) {
	names := strings.Join(commandNames(), " ")
	for _, want := range []string{"doctor", "completion", "chat", "ask", "account", "logout"} {
		if !strings.Contains(" "+names+" ", " "+want+" ") {
			t.Errorf("command table lacks %q", want)
		}
	}
}

func TestCompletionCoversSkillAndHelpSubcommands(t *testing.T) {
	for _, sub := range []string{"print", "install", "path"} {
		if !slices.Contains(skillSubcommands, sub) {
			t.Errorf("skillSubcommands lacks %q", sub)
		}
	}
	cmds := strings.Join(commandNames(), " ")
	skill := strings.Join(skillSubcommands, " ")
	fragments := map[string][]string{
		"bash": {
			`skill) COMPREPLY=($(compgen -W "` + skill + `" -- "$cur")) ;;`,
			`help) COMPREPLY=($(compgen -W "` + cmds + `" -- "$cur")) ;;`,
		},
		"zsh": {
			`skill) compadd -- ` + skill + ` ;;`,
			`help) compadd -- ` + cmds + ` ;;`,
		},
		"fish": {
			`complete -c musechat -n '__fish_seen_subcommand_from skill' -a '` + skill + `'`,
			`complete -c musechat -n '__fish_seen_subcommand_from help' -a '` + cmds + `'`,
		},
		"powershell": {
			`'skill' { $candidates = '` + skill + `'.Split(' ') }`,
			`'help' { $candidates = '` + cmds + `'.Split(' ') }`,
		},
	}
	for _, shell := range completionShells {
		script, err := completionScript(shell)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range fragments[shell] {
			if !strings.Contains(script, want) {
				t.Errorf("%s completion lacks %q", shell, want)
			}
		}
	}
}

func TestCompletionRejectsUnknownShell(t *testing.T) {
	if err := printShellScript([]string{"tcsh"}, completionScript); err == nil {
		t.Fatal("unknown shell accepted")
	}
	if err := printShellScript(nil, completionScript); err == nil {
		t.Fatal("missing shell accepted")
	}
}

func TestHelpDocumentsCommandsAndExitCodes(t *testing.T) {
	text := helpText(makePainter(false))
	for _, name := range commandNames() {
		if name == "accounts" || name == "ask" || name == "whoami" || name == "help" {
			continue // aliases are documented next to their command
		}
		if !strings.Contains(text, name) {
			t.Errorf("help lacks command %q", name)
		}
	}
	for _, want := range []string{"Exit codes", "130", "--raw"} {
		if !strings.Contains(text, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}

func TestFileFlagsAreRealValueFlags(t *testing.T) {
	for _, name := range []string{"state-dir", "cookies-file", "output-file", "out", "dir"} {
		if !valueFlags[name] {
			t.Errorf("--%s is not a value flag", name)
		}
		if !slices.Contains(fileFlags, name) {
			t.Errorf("fileFlags lacks %q", name)
		}
	}
}

func TestBashCompletionFallsBackToFilenames(t *testing.T) {
	script, _ := completionScript("bash")
	if !strings.Contains(script, "complete -o default -F _musechat musechat") {
		t.Error("bash completion lacks -o default, so path-valued flags cannot complete files")
	}
	if !strings.Contains(script, `eval "$(musechat completion bash)"`) {
		t.Error("bash completion does not document eval, which bash 3.2 on macOS needs")
	}
	for _, name := range fileFlags {
		if !strings.Contains(script, "--"+name) {
			t.Errorf("bash script ignores --%s", name)
		}
	}
}

func TestBashCompletionBehaviour(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || exec.Command(bash, "-c", "true").Run() != nil {
		t.Skip("bash not usable")
	}
	script, _ := completionScript("bash")
	harness := script + `
run() { COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); COMPREPLY=(); _musechat; printf '%s\n' "${COMPREPLY[*]}"; }
printf 'file=[%s]\n' "$(run musechat --state-dir '')"
printf 'flags=[%s]\n' "$(run musechat --sta)"
printf 'cmds=[%s]\n' "$(run musechat ac)"
printf 'skill=[%s]\n' "$(run musechat skill '')"
printf 'help=[%s]\n' "$(run musechat help ac)"
complete -p musechat
`
	out, err := exec.Command(bash, "-c", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	text := strings.ReplaceAll(string(out), "\r", "")
	for _, want := range []string{"file=[]\n", "flags=[--state-dir]\n", "cmds=[account accounts]\n", "skill=[print install path]\n", "help=[account accounts]\n", "-o default"} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
}

func TestZshCompletionGuardsCompdef(t *testing.T) {
	guard := "(( $+functions[compdef] )) || { autoload -Uz compinit && compinit; }"
	for name, script := range map[string]func() (string, error){
		"completion": func() (string, error) { return completionScript("zsh") },
		"init":       func() (string, error) { return initScript("zsh") },
	} {
		text, err := script()
		if err != nil {
			t.Fatal(err)
		}
		guardAt, compdefAt := strings.Index(text, guard), strings.Index(text, "\ncompdef _musechat musechat")
		if guardAt < 0 || compdefAt < 0 || guardAt > compdefAt {
			t.Errorf("zsh %s: compdef is not preceded by the compinit guard", name)
		}
	}
	text, _ := completionScript("zsh")
	if !strings.Contains(text, "_files") {
		t.Error("zsh completion does not complete files for path flags")
	}
}

func TestFishCompletionForcesFilesForPathFlags(t *testing.T) {
	script, _ := completionScript("fish")
	for _, name := range fileFlags {
		if !strings.Contains(script, "complete -c musechat -l "+name+" -rF\n") {
			t.Errorf("fish: --%s lacks -rF", name)
		}
	}
	if !strings.Contains(script, "complete -c musechat -l timeout -r\n") {
		t.Error("fish: ordinary value flags must keep plain -r")
	}
}
