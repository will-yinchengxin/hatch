package strutil

import (
	"reflect"
	"testing"
)

func TestRegistryIDNormalization(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{" @Scope/my.tool-mcp ", "scope-my-tool"},
		{"Hello 世界 App-server", "hello-app"},
		{"世界", ""},
	} {
		if got := SanitizeID(tc.input); got != tc.want || ValidID(got) != (got != "") {
			t.Errorf("SanitizeID(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestStringMapCopyAndKeys(t *testing.T) {
	original := map[string]string{"b": "first", "a": "second", " ": "blank"}
	cloned := CloneMap(original)
	cloned["b"] = "changed"
	if original["b"] != "first" || !reflect.DeepEqual(SortedKeys(cloned), []string{"a", "b"}) {
		t.Fatalf("unexpected clone or keys: %v / %v", original, SortedKeys(cloned))
	}
}
