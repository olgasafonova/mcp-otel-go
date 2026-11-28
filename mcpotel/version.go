package mcpotel

import (
	"runtime/debug"
	"strings"
	"sync"
)

// modulePath is the Go module this package ships in.
const modulePath = "github.com/olgasafonova/mcp-otel-go"

// instrumentationVersion is the version reported on the OTel instrumentation
// scope of every span and metric. It comes from the running binary's build
// info rather than a constant, so it cannot fall behind the release tag.
var instrumentationVersion = sync.OnceValue(func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return versionFrom(info)
})

// versionFrom finds this module's version in info, without the leading "v".
// It returns "" when the version is unknown, for example under a replace
// directive pointing at a local directory; OTel treats that as "not set".
func versionFrom(info *debug.BuildInfo) string {
	mod := findModule(info)
	if mod == nil {
		return ""
	}
	if mod.Replace != nil {
		mod = mod.Replace
	}
	if mod.Version == "(devel)" {
		return ""
	}
	return strings.TrimPrefix(mod.Version, "v")
}

// findModule returns this module's entry: the main module when building this
// repo's own examples, a dependency everywhere else.
func findModule(info *debug.BuildInfo) *debug.Module {
	if info.Main.Path == modulePath {
		return &info.Main
	}
	for _, dep := range info.Deps {
		if dep.Path == modulePath {
			return dep
		}
	}
	return nil
}
