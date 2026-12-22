package browser

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// lookupFunc resolves one candidate (a path or a command name) to an
// executable. Tests inject a fake so results do not depend on the machine.
type lookupFunc func(candidate string) (string, bool)

// lookupOne resolves a candidate: a path when it contains a separator,
// otherwise a command found on PATH.
func lookupOne(candidate string) (string, bool) {
	if strings.ContainsAny(candidate, `/\`) {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, true
		}
		return "", false
	}
	if path, err := exec.LookPath(candidate); err == nil {
		return path, true
	}
	return "", false
}

// findCandidate returns the first candidate that exists.
func findCandidate(candidates []string) (string, bool) {
	for _, candidate := range candidates {
		if path, ok := lookupOne(candidate); ok {
			return path, true
		}
	}
	return "", false
}

// chromiumCandidate is one launch target for a Chromium-based browser family.
type chromiumCandidate struct {
	family string
	target string
}

// windowsBrowsers lists each family's path below an install root.
var windowsBrowsers = []struct{ family, rel string }{
	{"chrome", `Google\Chrome\Application\chrome.exe`},
	{"edge", `Microsoft\Edge\Application\msedge.exe`},
	{"brave", `BraveSoftware\Brave-Browser\Application\brave.exe`},
	{"vivaldi", `Vivaldi\Application\vivaldi.exe`},
	{"opera", `Opera\opera.exe`},
	{"chromium", `Chromium\Application\chrome.exe`},
}

// chromiumCandidates returns launch targets in default order: Chrome, Edge,
// Brave, Vivaldi, Opera, then plain Chromium. Beta and Canary builds are not
// listed; set MUSE_BROWSER to use one.
func chromiumCandidates(goos string, getenv func(string) string) []chromiumCandidate {
	var out []chromiumCandidate
	add := func(family string, targets ...string) {
		for _, target := range targets {
			out = append(out, chromiumCandidate{family, target})
		}
	}
	switch goos {
	case "windows":
		roots := []string{getenv("ProgramFiles"), getenv("ProgramFiles(x86)"), getenv("LOCALAPPDATA")}
		if roots[0] == "" {
			roots[0] = `C:\Program Files`
		}
		if roots[1] == "" {
			roots[1] = `C:\Program Files (x86)`
		}
		for _, browser := range windowsBrowsers {
			seen := map[string]bool{}
			for index, root := range roots {
				root = strings.TrimRight(root, `\/`)
				if root == "" {
					continue
				}
				// Opera installs per user under LOCALAPPDATA\Programs.
				if browser.family == "opera" && index == 2 {
					root += `\Programs`
				}
				if target := root + `\` + browser.rel; !seen[target] {
					seen[target] = true
					add(browser.family, target)
				}
			}
		}
	case "darwin":
		add("chrome", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
		add("edge", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge")
		add("brave", "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser")
		add("vivaldi", "/Applications/Vivaldi.app/Contents/MacOS/Vivaldi")
		add("opera", "/Applications/Opera.app/Contents/MacOS/Opera")
		add("chromium", "/Applications/Chromium.app/Contents/MacOS/Chromium")
	default:
		add("chrome", "google-chrome", "google-chrome-stable")
		add("edge", "microsoft-edge", "microsoft-edge-stable")
		add("brave", "brave-browser", "brave", "brave-browser-stable")
		add("vivaldi", "vivaldi", "vivaldi-stable")
		add("opera", "opera")
		add("chromium", "chromium", "chromium-browser")
	}
	return out
}

// orderCandidates moves the preferred family (the user's default browser)
// first and keeps the rest in order.
func orderCandidates(candidates []chromiumCandidate, preferred string) []chromiumCandidate {
	if preferred == "" {
		return candidates
	}
	ordered := make([]chromiumCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.family == preferred {
			ordered = append(ordered, candidate)
		}
	}
	for _, candidate := range candidates {
		if candidate.family != preferred {
			ordered = append(ordered, candidate)
		}
	}
	return ordered
}

// pickExecutable chooses the browser to launch: MUSE_BROWSER first, then the
// user's default browser when it is Chromium-based, then the ordered list.
func pickExecutable(goos string, getenv func(string) string, preferred string, lookup lookupFunc) (string, error) {
	if override := getenv("MUSE_BROWSER"); override != "" {
		if path, ok := lookup(override); ok {
			return path, nil
		}
	}
	for _, candidate := range orderCandidates(chromiumCandidates(goos, getenv), preferred) {
		if path, ok := lookup(candidate.target); ok {
			return path, nil
		}
	}
	return "", errors.New("cannot find Chrome, Edge, Brave or another Chromium-based browser; install one or set MUSE_BROWSER")
}

func findExecutable() (string, error) {
	return pickExecutable(runtime.GOOS, os.Getenv, defaultChromiumFamily(), lookupOne)
}
