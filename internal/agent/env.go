package agent

import (
	"runtime"
	"strings"
)

// noCwdExecVar makes cmd.exe and the Windows loader skip the current
// directory when they look up a program, so a planted git.exe in the workspace
// is never run.
const noCwdExecVar = "NoDefaultCurrentDirectoryInExePath"

// safeEnvNames are the only variables commands inherit (upper case).
var safeEnvNames = map[string]bool{
	"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "SYSTEMDRIVE": true, "COMSPEC": true, "WINDIR": true,
	"TEMP": true, "TMP": true, "TMPDIR": true, "HOME": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
	"GOPATH": true, "GOCACHE": true, "GOMODCACHE": true, "GOFLAGS": true, "GOROOT": true,
	"LANG": true, "TERM": true, "USER": true, "USERNAME": true, "SHELL": true,
	"NODEFAULTCURRENTDIRECTORYINEXEPATH": true,
}

// safeEnvPrefixes cover families such as LC_ALL and ProgramFiles(x86).
var safeEnvPrefixes = []string{"LC_", "PROGRAMFILES"}

// ScrubEnv keeps only an allowlist of harmless variables from an
// os.Environ()-style list, so commands the model proposes cannot read
// credentials, and forces NoDefaultCurrentDirectoryInExePath=1.
func ScrubEnv(environ []string) []string { return scrubEnv(environ, runtime.GOOS) }

func scrubEnv(environ []string, goos string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if isSafeEnv(kv) {
			out = append(out, kv)
		}
	}
	return withNoCwdExec(absolutePathOnly(out, goos))
}

// absolutePathOnly drops empty, "." and other relative PATH entries on
// non-Windows systems, where they mean the current directory, so a planted
// "./ls" cannot run. A PATH with nothing left is removed (the shell then uses
// its built-in default) because an empty PATH would search the current
// directory.
func absolutePathOnly(env []string, goos string) []string {
	if goos == "windows" {
		return env
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if name != "PATH" {
			out = append(out, kv)
			continue
		}
		var keep []string
		for _, dir := range strings.Split(value, ":") {
			if strings.HasPrefix(dir, "/") {
				keep = append(keep, dir)
			}
		}
		if len(keep) > 0 {
			out = append(out, "PATH="+strings.Join(keep, ":"))
		}
	}
	return out
}

// commandEnv is the environment a command starts with: the scrubbed one plus
// settings that make git and ssh fail fast instead of prompting, because a
// command cannot be given input.
func commandEnv(env []string, goos string) []string {
	out := withNoCwdExec(absolutePathOnly(env, goos))
	kept := out[:0:0]
	haveSSH := false
	for _, kv := range out {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "SSH_ASKPASS", "GIT_ASKPASS", "GIT_TERMINAL_PROMPT":
			continue
		case "GIT_SSH_COMMAND":
			haveSSH = true
		}
		kept = append(kept, kv)
	}
	kept = append(kept, "GIT_TERMINAL_PROMPT=0")
	if !haveSSH {
		kept = append(kept, "GIT_SSH_COMMAND=ssh -oBatchMode=yes")
	}
	return kept
}

// withNoCwdExec returns a copy of env whose NoDefaultCurrentDirectoryInExePath
// is exactly 1.
func withNoCwdExec(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); !strings.EqualFold(name, noCwdExecVar) {
			out = append(out, kv)
		}
	}
	return append(out, noCwdExecVar+"=1")
}

func isSafeEnv(kv string) bool {
	// "=C:=C:\dir" entries hold Windows per-drive working directories.
	if strings.HasPrefix(kv, "=") {
		return true
	}
	name, _, _ := strings.Cut(kv, "=")
	name = strings.ToUpper(name)
	if safeEnvNames[name] {
		return true
	}
	for _, prefix := range safeEnvPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
