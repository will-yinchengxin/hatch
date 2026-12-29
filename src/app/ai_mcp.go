package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"hatch/ai/mcp"
	"hatch/core/config"
	"hatch/core/fsutil"
)

// ─── AI · MCP ────────────────────────────────────────────────────────────────
//
// Claude Code, Codex and Antigravity config files are the source of truth (hatch/ai/mcp scans
// and edits them in place). Hatch only persists config.MCPMeta: origin, entries
// it parked while disabled (Claude has no off switch) and last probe results.

// GetMCPInventory scans every client config; includeCLI also asks the CLIs
// for plugin / connector servers (slow: claude health-checks each server).
func (a *App) GetMCPInventory(includeCLI bool) mcp.Inventory {
	a.waitReady()
	a.mu.RLock()
	opt := mcp.ScanOptions{
		IncludeCLI: includeCLI,
	}
	for _, meta := range a.cfg.MCPMeta {
		opt.Meta = append(opt.Meta, meta.Clone())
	}
	for _, server := range a.cfg.LegacyMCPServers {
		opt.Legacy = append(opt.Legacy, server.Clone())
	}
	for _, d := range a.cfg.Directories {
		opt.ExtraProjects = append(opt.ExtraProjects, d.Path)
	}
	a.mu.RUnlock()
	return mcp.Scan(opt)
}

// GetMCPCatalog returns the curated starter list.
func (a *App) GetMCPCatalog() []mcp.CatalogItem { return mcp.Catalog() }

// ParseMCPInput turns pasted text into drafts; registry names are resolved
// online. Drafts only fill the form — nothing is written.
func (a *App) ParseMCPInput(text string) (mcp.ParseResult, error) {
	res, err := mcp.Parse(text)
	if err != nil || res.RegistryName == "" {
		return res, err
	}
	drafts, err := a.LookupMCPRegistry(res.RegistryName)
	if err != nil {
		return res, err
	}
	res.Drafts = drafts
	return res, nil
}

// SearchMCPRegistry searches the official MCP Registry by name.
func (a *App) SearchMCPRegistry(query string) ([]mcp.RegistryHit, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return mcp.SearchRegistry(ctx, query)
}

// LookupMCPRegistry resolves an exact registry name into install drafts.
func (a *App) LookupMCPRegistry(name string) ([]mcp.Draft, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return mcp.LookupRegistry(ctx, name)
}

// PreviewMCPApply dry-runs an apply and returns per-location before/after.
func (a *App) PreviewMCPApply(req mcp.ApplyRequest) mcp.ApplyPlan {
	return mcp.Plan(req)
}

// ApplyMCP writes one server definition to the chosen locations.
func (a *App) ApplyMCP(req mcp.ApplyRequest) error {
	if err := a.waitConfigReady(); err != nil {
		return err
	}
	a.mcpOpMu.Lock()
	defer a.mcpOpMu.Unlock()
	if err := mcp.Apply(req); err != nil {
		return err
	}
	return a.updateMCPMeta(req.Name, func(m *config.MCPMeta) {
		if req.Origin != "" && req.Origin != "edit" {
			m.Origin = req.Origin
		}
		for _, loc := range req.Targets {
			delete(m.Parked, loc.Key())
		}
	}, req.Name)
}

// SetMCPEnabled turns one entry on/off without losing its definition.
func (a *App) SetMCPEnabled(name, locKey string, enabled bool) error {
	if err := a.waitConfigReady(); err != nil {
		return err
	}
	loc, err := mcp.ParseLocationKey(locKey)
	if err != nil {
		return err
	}
	a.mcpOpMu.Lock()
	defer a.mcpOpMu.Unlock()
	parked := a.mcpParked(name, locKey)
	persist := func(newParked string) error {
		return a.updateMCPMeta(name, func(m *config.MCPMeta) {
			if newParked == "" {
				delete(m.Parked, locKey)
			} else {
				if m.Parked == nil {
					m.Parked = map[string]string{}
				}
				m.Parked[locKey] = newParked
			}
		}, "")
	}
	next, err := mcp.SetEnabled(name, loc, enabled, parked, persist)
	if err != nil || (loc.Client == mcp.ClientClaude && !enabled) {
		return err
	}
	return persist(next)
}

// RemoveMCPEntry deletes one entry (and any parked copy) at a location.
func (a *App) RemoveMCPEntry(name, locKey string) error {
	if err := a.waitConfigReady(); err != nil {
		return err
	}
	loc, err := mcp.ParseLocationKey(locKey)
	if err != nil {
		return err
	}
	a.mcpOpMu.Lock()
	defer a.mcpOpMu.Unlock()
	if err := mcp.Remove(name, loc); err != nil {
		return err
	}
	return a.updateMCPMeta(name, func(m *config.MCPMeta) {
		delete(m.Parked, locKey)
		delete(m.LastProbe, locKey)
	}, "")
}

// CopyMCPEntry copies the entry at fromKey to every toKeys location (also
// used to resolve drift: copy the version you trust over the others).
func (a *App) CopyMCPEntry(name, fromKey string, toKeys []string) error {
	src, err := a.findMCPEntry(name, fromKey)
	if err != nil {
		return err
	}
	req := mcp.ApplyRequest{Name: name, Spec: src.Spec, SourceClient: src.Location.Client, Origin: "copy:" + fromKey}
	if src.Location.Client == mcp.ClientDesktop {
		req.SourceClient = mcp.ClientClaude
	}
	for _, k := range toKeys {
		loc, err := mcp.ParseLocationKey(k)
		if err != nil {
			return err
		}
		req.Targets = append(req.Targets, loc)
	}
	return a.ApplyMCP(req)
}

// ProbeMCP connects to one entry as an MCP client and stores the result.
func (a *App) ProbeMCP(name, locKey string) (config.MCPProbe, error) {
	if err := a.waitConfigReady(); err != nil {
		return config.MCPProbe{}, err
	}
	e, err := a.findMCPEntry(name, locKey)
	if err != nil {
		return config.MCPProbe{}, err
	}
	res := mcp.Probe(e)
	err = a.updateMCPMeta(name, func(m *config.MCPMeta) {
		if m.LastProbe == nil {
			m.LastProbe = map[string]config.MCPProbe{}
		}
		m.LastProbe[locKey] = res
	}, "")
	return res, err
}

// SetMCPDisabledTools writes Codex disabled_tools for one entry.
func (a *App) SetMCPDisabledTools(name, locKey string, disabled []string) error {
	loc, err := mcp.ParseLocationKey(locKey)
	if err != nil {
		return err
	}
	a.mcpOpMu.Lock()
	defer a.mcpOpMu.Unlock()
	return mcp.SetCodexDisabledTools(name, loc, disabled)
}

// DiscardLegacyMCP drops a pre-redesign registry entry that was never synced.
func (a *App) DiscardLegacyMCP(name string) error {
	return a.updateConfig(func(cfg *config.Config) error {
		kept := cfg.LegacyMCPServers[:0]
		for _, s := range cfg.LegacyMCPServers {
			if s.ID != name {
				kept = append(kept, s)
			}
		}
		cfg.LegacyMCPServers = kept
		return nil
	})
}

// findMCPEntry locates a live (or parked) entry by name and location key.
func (a *App) findMCPEntry(name, locKey string) (mcp.Entry, error) {
	inv := a.GetMCPInventory(false)
	for _, r := range inv.Rows {
		if r.Name != name {
			continue
		}
		for _, e := range r.Entries {
			if e.LocationKey == locKey {
				return e, nil
			}
		}
	}
	return mcp.Entry{}, fmt.Errorf("找不到 MCP「%s」(%s)，可能已被其他程序修改，请刷新", name, locKey)
}

func (a *App) mcpParked(name, locKey string) string {
	a.waitReady()
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, m := range a.cfg.MCPMeta {
		if m.Name == name {
			return m.Parked[locKey]
		}
	}
	return ""
}

// updateMCPMeta edits (creating if needed) the overlay for name, drops empty
// overlays, mirrors parked entries to disk and, when dropLegacy is set, removes
// the same-named legacy registry entry.
func (a *App) updateMCPMeta(name string, edit func(m *config.MCPMeta), dropLegacy string) error {
	if err := a.waitConfigReady(); err != nil {
		return err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	next := a.GetConfig()
	idx := -1
	for i := range next.MCPMeta {
		if next.MCPMeta[i].Name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		next.MCPMeta = append(next.MCPMeta, config.MCPMeta{Name: name})
		idx = len(next.MCPMeta) - 1
	}
	m := &next.MCPMeta[idx]
	before := m.Clone()
	edit(m)
	if len(m.Parked) == 0 {
		m.Parked = nil
	}
	if len(m.LastProbe) == 0 {
		m.LastProbe = nil
	}
	mirrorChanged := !maps.Equal(before.Parked, m.Parked)
	if mirrorChanged {
		if err := writeParkedMirror(*m); err != nil {
			return err
		}
	}
	if m.Origin == "" && m.Notes == "" && m.Parked == nil && m.LastProbe == nil {
		next.MCPMeta = append(next.MCPMeta[:idx], next.MCPMeta[idx+1:]...)
	}
	if dropLegacy != "" {
		kept := next.LegacyMCPServers[:0]
		for _, s := range next.LegacyMCPServers {
			if s.ID != dropLegacy {
				kept = append(kept, s)
			}
		}
		next.LegacyMCPServers = kept
	}
	if err := a.commitConfig(next); err != nil {
		if mirrorChanged {
			return errors.Join(err, writeParkedMirror(before))
		}
		return err
	}
	return nil
}

// writeParkedMirror keeps a copy of parked entries outside config.json so a
// disabled Claude server survives even if Hatch's config is lost.
func writeParkedMirror(m config.MCPMeta) error {
	dir := fsutil.AppDataPath("mcp-parked")
	path := filepath.Join(dir, strings.ReplaceAll(m.Name, string(os.PathSeparator), "_")+".json")
	if len(m.Parked) == 0 {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m.Parked, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(path, data, 0600)
}

// ProbeMCPBatch accepts name|locationKey, for example docs|claude:user.
func (a *App) ProbeMCPBatch(keys []string) (map[string]mcp.ProbeResult, error) {
	if len(keys) == 0 {
		return map[string]mcp.ProbeResult{}, nil
	}
	return a.probeMCPBatch(keys, a.GetMCPInventory)
}

func (a *App) probeMCPBatch(keys []string, scan func(bool) mcp.Inventory) (map[string]mcp.ProbeResult, error) {
	if err := a.waitConfigReady(); err != nil {
		return nil, err
	}
	initial := scan(false)
	versions := make(map[string]*config.MCPMeta, len(initial.Rows))
	for _, row := range initial.Rows {
		versions[row.Name] = row.Meta
	}
	results, entries, err := mcp.ProbeBatch(initial, keys)
	if err != nil {
		return nil, err
	}
	a.mcpOpMu.Lock()
	defer a.mcpOpMu.Unlock()
	a.configMu.Lock()
	defer a.configMu.Unlock()
	// Re-read client files after slow network probes, under the config writer lock.
	current := map[string]mcp.Entry{}
	for _, row := range scan(false).Rows {
		if !reflect.DeepEqual(versions[row.Name], row.Meta) {
			continue
		}
		for _, e := range row.Entries {
			e.Name = row.Name
			current[e.Name+"|"+e.LocationKey] = e
		}
	}
	next := a.GetConfig()
	changed := false
	byName := map[string]int{}
	for i, m := range next.MCPMeta {
		byName[m.Name] = i
	}
	for _, key := range keys {
		e := entries[key]
		if now, ok := current[key]; !ok || !reflect.DeepEqual(e, now) {
			continue
		}
		changed = true
		i, ok := byName[e.Name]
		if !ok {
			i = len(next.MCPMeta)
			byName[e.Name] = i
			next.MCPMeta = append(next.MCPMeta, config.MCPMeta{Name: e.Name})
		}
		meta := &next.MCPMeta[i]
		if meta.LastProbe == nil {
			meta.LastProbe = map[string]config.MCPProbe{}
		}
		result := results[key]
		result.Tools = slices.Clone(result.Tools)
		meta.LastProbe[e.LocationKey] = result
	}
	if !changed {
		return results, nil
	}
	if err := a.commitConfig(next); err != nil {
		return results, err
	}
	return results, nil
}
