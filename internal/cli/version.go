package cli

import (
	"runtime/debug"
	"strings"
)

// stampVersion is the version compiled into source builds. Release builds set
// Version with -ldflags; go install records the module version in build info.
const stampVersion = "0.2.1"

func resolvedVersion() string {
	build := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		build = info.Main.Version
	}
	return pickVersion(Version, build)
}

// pickVersion prefers an explicit ldflags value, then the module version that
// go install records, then the source stamp.
func pickVersion(stamped, build string) string {
	if stamped != "" && stamped != stampVersion {
		return stamped
	}
	if build != "" && build != "(devel)" &&
		!strings.Contains(build, "-0.") && !strings.Contains(build, "+") {
		return strings.TrimPrefix(build, "v")
	}
	if stamped == "" {
		return stampVersion
	}
	return stamped
}
