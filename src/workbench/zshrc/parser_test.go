package zshrc

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseContentStageBoundaries(t *testing.T) {
	content := strings.Join([]string{
		"  # heading", "#  ", "# >>> Hatch managed block >>>", "export HATCH=hidden", "# <<< Hatch managed block <<<",
		" alias ls='ls -G'", `export PATH=\"$PATH:/bin\"`, "export VAR= value", "PATH=/bin", ".  ~/env", "source ~/other",
		"  function f() {", "    if true; then { echo hi; }; fi", "  }", "alias bare", "# Hatch managed block", "export AFTER=hidden",
	}, "\n")
	annotations := map[string]string{"comment:1": "section note", "ls": "alias note", "f": "function note", "PATH": "path note", "source:10": "sourced"}
	want := []Entry{
		{Type: "section", Key: "comment:1", Value: "heading", Note: "section note", LineNum: 1},
		{Type: "alias", Key: "ls", Value: "ls -G", Note: "alias note", LineNum: 6},
		{Type: "path", Key: "PATH", Value: `\"$PATH:/bin\"`, Note: "path note", LineNum: 7},
		{Type: "export", Key: "VAR", Value: " value", LineNum: 8},
		{Type: "path", Key: "PATH", Value: "/bin", Note: "path note", LineNum: 9},
		{Type: "source", Key: "source:10", Value: " ~/env", Note: "sourced", LineNum: 10},
		{Type: "source", Key: "source:11", Value: "~/other", LineNum: 11},
		{Type: "function", Key: "f", Value: "  function f() {\n    if true; then { echo hi; }; fi\n  }", Note: "function note", LineNum: 12},
		{Type: "other", Key: "other:15", Value: "alias bare", LineNum: 15},
	}
	if got := ParseContent(content, annotations); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if got := ParseContent("\n#\n# Hatch managed block\nexport ONLY=hidden", nil); got != nil {
		t.Fatalf("empty user section: %+v", got)
	}
}
