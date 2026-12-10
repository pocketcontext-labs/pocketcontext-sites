package appconfig

import (
	"runtime/debug"
	"strings"
	"testing"
)

// TestNoJSVMorGojaLinked keeps PocketContext Sites free of PocketBase's JavaScript
// VM plugin and goja runtime: all hooks and migrations are compiled Go.
func TestNoJSVMorGojaLinked(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Skip("build info unavailable")
	}
	for _, dep := range info.Deps {
		if strings.Contains(dep.Path, "dop251/goja") || strings.Contains(dep.Path, "plugins/jsvm") {
			t.Fatalf("unexpected JavaScript VM dependency linked: %s@%s", dep.Path, dep.Version)
		}
	}
}
