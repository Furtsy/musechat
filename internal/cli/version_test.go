package cli

import "testing"

func TestPickVersion(t *testing.T) {
	tests := []struct {
		name    string
		stamped string
		build   string
		want    string
	}{
		{"ldflags wins", "0.2.0", "v0.2.0", "0.2.0"},
		{"go install version", stampVersion, "v0.3.0", "0.3.0"},
		{"source build", stampVersion, "(devel)", stampVersion},
		{"local pseudo version", stampVersion, "v0.1.1-0.20261211213646-9dbd45b995b5+dirty", stampVersion},
		{"prerelease", stampVersion, "v0.2.0-rc.1", "0.2.0-rc.1"},
		{"no build info", stampVersion, "", stampVersion},
		{"empty stamp, installed", "", "v0.4.0", "0.4.0"},
		{"empty both", "", "", stampVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickVersion(tt.stamped, tt.build); got != tt.want {
				t.Fatalf("pickVersion(%q, %q) = %q, want %q", tt.stamped, tt.build, got, tt.want)
			}
		})
	}
}
