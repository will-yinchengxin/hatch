package config

import (
	"maps"
	"slices"
)

// Clone detaches the nested values before a script leaves its owner's lock.
func (m ScriptMeta) Clone() ScriptMeta {
	m.Commands = slices.Clone(m.Commands)
	m.Args = slices.Clone(m.Args)
	m.Presets = slices.Clone(m.Presets)
	m.Tags = slices.Clone(m.Tags)
	m.Env = maps.Clone(m.Env)
	m.Requires = slices.Clone(m.Requires)
	m.PreScripts = slices.Clone(m.PreScripts)
	return m
}

func (m MCPMeta) Clone() MCPMeta {
	m.Parked = maps.Clone(m.Parked)
	m.LastProbe = maps.Clone(m.LastProbe)
	for loc, probe := range m.LastProbe {
		probe.Tools = slices.Clone(probe.Tools)
		m.LastProbe[loc] = probe
	}
	return m
}

func (m LegacyMCPServer) Clone() LegacyMCPServer {
	m.Args = slices.Clone(m.Args)
	m.Env = maps.Clone(m.Env)
	m.HTTPHeaders = maps.Clone(m.HTTPHeaders)
	return m
}

func (p AntigravityPreset) Clone() AntigravityPreset {
	if p.EnableTerminalSandbox != nil {
		value := *p.EnableTerminalSandbox
		p.EnableTerminalSandbox = &value
	}
	return p
}

// Clone preserves nil and explicit empty collection values used by the UI.
func (c *Config) Clone() *Config {
	if c == nil {
		return nil
	}
	out := *c
	out.Directories = slices.Clone(c.Directories)
	out.Exports = slices.Clone(c.Exports)
	out.OverrideMeta = CloneScriptMetas(c.OverrideMeta)
	out.ZshrcAnnotations = maps.Clone(c.ZshrcAnnotations)
	out.DocLinks = slices.Clone(c.DocLinks)
	out.AIProviders = slices.Clone(c.AIProviders)
	out.PromptTemplates = maps.Clone(c.PromptTemplates)
	out.ClaudeCodePresets = slices.Clone(c.ClaudeCodePresets)
	out.CodexPresets = slices.Clone(c.CodexPresets)
	out.AntigravityPresets = slices.Clone(c.AntigravityPresets)
	for i := range out.AntigravityPresets {
		out.AntigravityPresets[i] = out.AntigravityPresets[i].Clone()
	}
	out.ScriptOrders = maps.Clone(c.ScriptOrders)
	for dir, order := range out.ScriptOrders {
		out.ScriptOrders[dir] = slices.Clone(order)
	}
	out.MCPMeta = slices.Clone(c.MCPMeta)
	for i, meta := range out.MCPMeta {
		out.MCPMeta[i] = meta.Clone()
	}
	out.LegacyMCPServers = slices.Clone(c.LegacyMCPServers)
	for i, server := range out.LegacyMCPServers {
		out.LegacyMCPServers[i] = server.Clone()
	}
	out.Hooks = slices.Clone(c.Hooks)
	for i := range out.Hooks {
		out.Hooks[i].Args = slices.Clone(out.Hooks[i].Args)
	}
	return &out
}

func CloneScriptMetas(src map[string]ScriptMeta) map[string]ScriptMeta {
	out := maps.Clone(src)
	for path, meta := range out {
		out[path] = meta.Clone()
	}
	return out
}
