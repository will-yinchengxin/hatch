package autostart

import (
	"encoding/xml"
	"io"
	"os"
	"strings"
	"testing"
)

func TestSetEnabledInIsolatedHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if Enabled() {
		t.Fatal("new home already has a LaunchAgent")
	}
	if err := SetEnabled(true); err != nil || !Enabled() {
		t.Fatalf("LaunchAgent was not installed: %v", err)
	}
	data, err := os.ReadFile(plistPath())
	if err != nil || !strings.Contains(string(data), label) {
		t.Fatalf("invalid LaunchAgent: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := SetEnabled(false); err != nil || Enabled() {
			t.Fatalf("LaunchAgent was not removed: %v", err)
		}
	}
}

func TestPlistEscapesAndOpensAppBundle(t *testing.T) {
	const path = "/Applications/测试 & 工具.app"
	decoder := xml.NewDecoder(strings.NewReader(plist(path)))
	var values []string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if el, ok := token.(xml.StartElement); ok && el.Name.Local == "string" {
			var value string
			if err := decoder.DecodeElement(&value, &el); err != nil {
				t.Fatal(err)
			}
			values = append(values, value)
		}
	}
	if len(values) != 3 || values[1] != "/usr/bin/open" || values[2] != path {
		t.Fatalf("unexpected launch arguments: %v", values)
	}
}
