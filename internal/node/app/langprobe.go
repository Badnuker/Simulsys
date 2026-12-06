package app

import (
	"os"
	"os/exec"
	"strings"
)

// Node-local compiler overrides shared with plugin.oi_coding's language registry
// (plugins/oi_coding/languages.go). Kept as literals to avoid a node -> plugin import.
const (
	envOIGCCBin     = "SIMULSYS_OI_GCC_BIN"
	envOIGPPBin     = "SIMULSYS_OI_GPP_BIN"
	envOIPython3Bin = "SIMULSYS_OI_PYTHON3_BIN"
)

// LookPathFunc resolves an executable name to a path (exec.LookPath-compatible).
type LookPathFunc func(file string) (string, error)

// ProbeLanguageCapabilities returns the lang:* Node Capabilities whose toolchains are
// resolvable via lookup. getenv supplies node-local compiler overrides
// (SIMULSYS_OI_GCC_BIN / SIMULSYS_OI_GPP_BIN / SIMULSYS_OI_PYTHON3_BIN). Nil arguments
// default to exec.LookPath and os.Getenv.
//
// This is a best-effort host-side heuristic: it only ever ADDS capabilities and never
// removes anything configured manually through SIMULSYS_NODE_CAPABILITIES.
func ProbeLanguageCapabilities(lookup LookPathFunc, getenv func(string) string) []string {
	if lookup == nil {
		lookup = exec.LookPath
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	override := func(env string, defaults ...string) []string {
		if v := strings.TrimSpace(getenv(env)); v != "" {
			return []string{v}
		}
		return defaults
	}
	probes := []struct {
		capability string
		candidates []string
	}{
		{"lang:c", override(envOIGCCBin, "gcc")},
		{"lang:cpp", override(envOIGPPBin, "g++")},
		{"lang:python3", override(envOIPython3Bin, "python3", "pypy3")},
	}
	var caps []string
	for _, p := range probes {
		for _, bin := range p.candidates {
			if _, err := lookup(bin); err == nil {
				caps = append(caps, p.capability)
				break
			}
		}
	}
	return caps
}
