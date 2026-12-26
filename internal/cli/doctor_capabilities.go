package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/klarkxy/doro/internal/mcpserver"
	"github.com/klarkxy/doro/internal/preset"
)

// Only aggregate metadata leaves the discovery boundary. In particular, raw
// names, endpoints, paths and loader errors must not reach the report.
type doctorCapabilities struct {
	presets, downstream, local   int
	visible, restricted, unknown int
	summaryShown, summaryLimit   int
	trustRestricted              bool
}

// readDoctorCapabilities is the integration point for the shared discovery
// catalog. For now use only existing declarations and the runtime's package
// name filter. Never Apply presets, load JS, or connect a bridge to inspect it.
func readDoctorCapabilities(reg *preset.Registry, flags CommonFlags) (doctorCapabilities, string) {
	var c doctorCapabilities
	presets, err := reg.Resolve(flags.Presets)
	if errors.Is(err, preset.ErrPresetConflict) {
		return c, "Conflicting presets. Choose one filesystem preset."
	}
	if err != nil {
		return c, "Unregistered preset. Check preset names in the MCP configuration."
	}
	servers, err := preset.ParseMCPServerSpecs(flags.MCPServers)
	if err != nil {
		return c, "Check downstream declarations and use a unique name for each MCP server."
	}
	c.presets, c.downstream = len(presets), len(servers)

	// The named window owns session even when no user modules are mounted.
	names := map[string]bool{"session": true}
	for _, p := range presets {
		provider, ok := p.(preset.PromptProvider)
		if !ok {
			c.unknown++
			continue
		}
		owned := provider.OwnedModules()
		if p.Name() == preset.CodingPresetName {
			// OwnedModules lists only native exports, not the two JS packages.
			owned = append(owned, "$", "process")
		}
		for _, name := range owned {
			if names[name] {
				return c, "Preset name conflict. Remove overlapping module declarations."
			}
			names[name] = true
		}
	}
	if len(servers) > 0 {
		if names["mcp"] {
			return c, "Preset conflicts with the downstream MCP namespace."
		}
		names["mcp"] = true
		for _, server := range servers {
			if names["mcp/"+server.Name] {
				return c, "Preset and downstream MCP module names conflict."
			}
			names["mcp/"+server.Name] = true
		}
	}
	if dir := strings.TrimSpace(flags.ModulesDir); dir != "" {
		local, err := mcpserver.NewDirModuleRegistry(dir)
		if err != nil {
			return c, "Check that --modules-dir exists and can be listed."
		}
		for _, module := range local.ListAvailable() {
			if names[module.Name] {
				return c, "Local module name conflict. Check preset, session and downstream MCP names."
			}
			names[module.Name] = true
			c.local++
		}
	}
	delete(names, "session")
	// Mirrors the local virtual module list in describeMCPCapabilities.
	c.summaryLimit = 8
	c.trustRestricted = CheckTrustMode(ModeMCP, flags.TrustMode, presets) != nil
	if c.trustRestricted {
		c.restricted = len(names)
	} else {
		c.visible = len(names)
		c.summaryShown = min(c.local, c.summaryLimit)
	}
	return c, ""
}

func (r *doctorReport) capabilities(reg *preset.Registry, flags CommonFlags) {
	c, problem := readDoctorCapabilities(reg, flags)
	if problem != "" {
		r.fail("capabilities", problem)
		r.skip("summary", "Resolve the declaration errors first.")
		return
	}
	if c.presets+c.downstream+c.local == 0 {
		r.skip("capabilities", "No optional MCP capabilities registered. The default window supports pure JS.")
		r.skip("summary", "No optional names to advertise.")
		return
	}
	r.pass("capabilities", fmt.Sprintf("Registered locally (presets=%d, downstream=%d, local modules=%d). No name conflicts detected.",
		c.presets, c.downstream, c.local))
	if c.unknown != 0 {
		r.skip("preset names", fmt.Sprintf("Skipped presets without static export metadata (%d).", c.unknown))
	}
	if c.trustRestricted {
		r.skip("visibility", fmt.Sprintf("0 visible, %d restricted by MCP trust policy.", c.restricted))
		r.skip("summary", "No names advertised under this policy.")
	} else {
		r.pass("visibility", fmt.Sprintf("%d names visible by declaration.", c.visible))
		r.pass("summary", fmt.Sprintf("%d of %d local module names fit the %d-name summary budget, %d omitted.",
			c.summaryShown, c.local, c.summaryLimit, c.local-c.summaryShown))
	}
	r.skip("live capabilities", "Untested. No user module, downstream service or business command was run.")
}
