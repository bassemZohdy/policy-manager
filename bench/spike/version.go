package main

import (
	"runtime/debug"
	"strings"
)

func depVersion(module string) string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, d := range info.Deps {
			if d.Path == module {
				if strings.HasPrefix(d.Version, "v") {
					return d.Version[1:]
				}
				return d.Version
			}
		}
	}
	return "unknown"
}
