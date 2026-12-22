package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/config"
)

type flags struct {
	values map[string]string
	multi  map[string][]string
	bools  map[string]bool
	args   []string
	// color is the config file's colour mode; empty means "auto".
	color string
	// cfg is the loaded config file. run() fills it before dispatching.
	cfg config.Config
}

var valueFlags = map[string]bool{
	"timeout":      true,
	"session":      true,
	"chat":         true,
	"cookie":       true,
	"cookies-file": true,
	"state-dir":    true,
	"email":        true,
	"phone":        true,
	"region":       true,
	"label":        true,
	"limit":        true,
	"file":         true,
	"addr":         true,
	"api-key":      true,
	"http":         true,
	"api-key-file": true,
	"width":        true,
	"format":       true,
	"out":          true,
	"dir":          true,
	"cmd":          true,
	"cmd-env":      true,
	"exit":         true,
	"output-file":  true,
	"height":       true,
	"queue-wait":   true,
	"param":        true,
	"query":        true,
	"body":         true,

	"max-steps":       true,
	"command-timeout": true,
}

var boolFlags = map[string]bool{
	"json":              true,
	"log-json":          true,
	"verbose":           true,
	"no-color":          true,
	"no-clear":          true,
	"new":               true,
	"continue":          true,
	"last":              true,
	"browser":           true,
	"cookie-stdin":      true,
	"stdin":             true,
	"help":              true,
	"version":           true,
	"raw":               true,
	"online":            true,
	"insecure-bind-any": true,
	"emulate-tools":     true,
	"rotate":            true,
	"snapshot":          true,
	"all":               true,
	"apply":             true,
	"list":              true,
	"remote":            true,
	"yes":               true,

	"dry-run":             true,
	"auto-edits":          true,
	"allow-safe-commands": true,
	"allow-broad-root":    true,
	"yes-i-understand":    true,
}

func parseArgs(argv []string) (flags, error) {
	result := flags{values: map[string]string{}, bools: map[string]bool{}}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "--":
			result.args = append(result.args, argv[index+1:]...)
			return result, nil
		case strings.HasPrefix(arg, "--"):
			consumed, err := result.parseLong(arg, argv[index+1:])
			if err != nil {
				return result, err
			}
			index += consumed
		default:
			if err := result.parseShort(arg); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

func (f *flags) setValue(name, value string) {
	if f.values == nil {
		f.values = map[string]string{}
	}
	if f.multi == nil {
		f.multi = map[string][]string{}
	}
	f.values[name] = value
	f.multi[name] = append(f.multi[name], value)
}

// allValues returns every occurrence of a value flag in command line order.
func (f flags) allValues(name string) []string {
	if len(f.multi[name]) > 0 {
		return append([]string(nil), f.multi[name]...)
	}
	if value := f.values[name]; value != "" {
		return []string{value}
	}
	return nil
}

// parseLong handles one --name[=value] argument. following holds the arguments
// after it; the result is how many of them a value flag consumed.
func (f *flags) parseLong(arg string, following []string) (int, error) {
	name, inline, hasInline := strings.Cut(arg[2:], "=")
	switch {
	case valueFlags[name]:
		if hasInline {
			f.setValue(name, inline)
			return 0, nil
		}
		if len(following) == 0 {
			return 0, usagef("--%s needs a value", name)
		}
		f.setValue(name, following[0])
		return 1, nil
	case boolFlags[name]:
		if hasInline {
			return 0, usagef("--%s does not take a value", name)
		}
		f.bools[name] = true
		return 0, nil
	}
	return 0, usagef("unknown flag %q", "--"+name)
}

func (f *flags) parseShort(arg string) error {
	switch arg {
	case "-h":
		f.bools["help"] = true
	case "-v":
		f.bools["version"] = true
	case "-r":
		f.bools["raw"] = true
	case "-n":
		f.bools["new"] = true
	case "-c":
		f.bools["continue"] = true
	default:
		if strings.HasPrefix(arg, "-") && arg != "-" {
			return usagef("unknown flag %q", arg)
		}
		f.args = append(f.args, arg)
	}
	return nil
}

func (f flags) value(name string) string { return f.values[name] }
func (f flags) has(name string) bool     { return f.bools[name] }

// intInRange parses the integer flag name, which must lie in [lo, hi]. An
// absent flag gives def.
func (f flags) intInRange(name string, lo, hi, def int) (int, error) {
	value := f.value(name)
	if value == "" {
		return def, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < lo || n > hi {
		return 0, usagef("--%s must be an integer between %d and %d", name, lo, hi)
	}
	return n, nil
}

// secondsInRange parses the flag name as a positive number of seconds up to
// maxSeconds. An absent flag gives def.
func (f flags) secondsInRange(name string, maxSeconds int, def time.Duration) (time.Duration, error) {
	value := f.value(name)
	if value == "" {
		return def, nil
	}
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil || seconds < 1 || seconds > float64(maxSeconds) {
		return 0, usagef("--%s must be a number between 1 and %d seconds", name, maxSeconds)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}
