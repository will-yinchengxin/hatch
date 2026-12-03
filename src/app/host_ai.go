package app

import (
	"hatch/ai/prompts"
	"hatch/hostmonitor"
)

func (a *App) DiagnoseHostStatus(focus string) (hostmonitor.HostDiagnosis, error) {
	ai, err := a.readyAI()
	if err != nil {
		return hostmonitor.HostDiagnosis{}, err
	}
	payload, err := a.hostStorageAnalyzer.CollectDiagnosis(focus)
	if err != nil {
		return hostmonitor.HostDiagnosis{}, err
	}
	raw, err := a.callAIOp(prompts.OpDiagnoseHost, ai, prompts.HostDiagnose, payload)
	if err != nil {
		return hostmonitor.HostDiagnosis{}, err
	}
	return hostmonitor.ParseHostDiagnosis(raw, ai.Model)
}
