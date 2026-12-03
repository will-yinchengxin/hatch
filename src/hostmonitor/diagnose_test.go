package hostmonitor

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDiagnosisPayloadPrivacy(t *testing.T) {
	home := "/Users/private-user"
	processes := []Process{{PID: 12, Name: home + "/bin/worker", Command: "worker --secret private-token", CPU: 7, Memory: 1024, StartToken: "private-token"}}
	ports := []Port{{Process: "worker", Address: "192.0.2.99:2345", Protocol: "TCP", Scope: "interface", Service: "private-token"}}
	report := StorageReport{
		Groups:    []StorageGroup{{Name: "下载", path: home + "/Downloads", Entries: []StorageUsage{{Path: home + "/Downloads/private-file"}}, Bytes: 1024}},
		TrashPath: home + "/.Trash",
	}
	payload := buildDiagnosisPayload(Snapshot{Errors: []string{"private-token"}}, Hardware{Chip: "Apple M4"}, processes, ports, summarizeDiagnosticStorage(report, home), strings.Repeat("慢", 301)+" "+home+"/Downloads", home)
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-user", "private-token", "192.0.2.99", "private-file", "command", "startToken"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("payload leaked %q", forbidden)
		}
	}
	if len([]rune(payload.Focus)) != 300 || !strings.Contains(string(encoded), "~/Downloads") ||
		len(payload.TopCPU) != 1 || payload.TopCPU[0].Name != "worker" ||
		len(payload.Ports) != 1 || payload.Ports[0].Port != 2345 {
		t.Fatalf("unexpected payload: %s", encoded)
	}
}

func TestDiagnosisResponse(t *testing.T) {
	result, err := ParseHostDiagnosis("模型补充说明\n\x60\x60\x60json\n{\"status\":\"healthy\",\"summary\":\"运行正常\"}\n\x60\x60\x60", "test-model")
	if err != nil || result.Status != "healthy" || result.Model != "test-model" || result.GeneratedAt == 0 {
		t.Fatalf("result = %+v, %v", result, err)
	}
	for _, raw := range []string{"unstructured", "{}", "{\"status\":\"unknown\",\"summary\":\"text\"}"} {
		if _, err := ParseHostDiagnosis(raw, "test-model"); err == nil {
			t.Errorf("accepted invalid response %s", raw)
		}
	}
}
