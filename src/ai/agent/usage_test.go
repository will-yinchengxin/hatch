package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatBeijingTime(t *testing.T) {
	if got := formatBeijingTime(0); got != "" {
		t.Fatalf("formatBeijingTime(0) = %q, want empty", got)
	}
	// 2026-10-30 02:00:00 UTC is 10:00:00 in Beijing.
	if got, want := formatBeijingTime(1793325600), "2026-10-30 10:00:00"; got != want {
		t.Fatalf("formatBeijingTime = %q, want %q", got, want)
	}
}

func quotaLine(timestamp string) string {
	return fmt.Sprintf("{\"timestamp\":%q,\"payload\":{\"type\":\"token_count\",\"rate_limits\":{\"primary\":{\"used_percent\":13}}}}\n", timestamp)
}

func TestRolloutIncrementalAndReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout-test.jsonl")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		got, ok := LoadLatestCodexRateLimitSnapshot(dir)
		if ok != (want != "") || got.Timestamp != want {
			t.Fatalf("want %q got %+v", want, got)
		}
	}
	appendBytes := func(data string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err = f.WriteString(data); err != nil {
			t.Fatal(err)
		}
	}
	initial := strings.Repeat("ignored\n", 20000) + quotaLine("03")
	write(path, initial)
	check("03")
	appendBytes(quotaLine("04")[:8])
	check("03")
	if rollouts.files[path].offset != int64(len(initial)) {
		t.Fatal("advanced past incomplete line")
	}
	appendBytes(quotaLine("04")[8:])
	check("04")
	if rollouts.files[path].offset != int64(len(initial)+len(quotaLine("04"))) {
		t.Fatal("invalid offset")
	}
	write(path, quotaLine("02"))
	check("02")
	write(path+".tmp", quotaLine("01")+strings.Repeat("x", 1000))
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
	check("01")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check("")
}

func BenchmarkCodexUsageIncremental(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "rollout-test.jsonl")
	line := quotaLine("02")
	if err := os.WriteFile(path, []byte(strings.Repeat("other\n", 200000)+quotaLine("01")), 0600); err != nil {
		b.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	LoadLatestCodexRateLimitSnapshot(dir)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err = f.WriteString(line); err != nil {
			b.Fatal(err)
		}
		if got, ok := LoadLatestCodexRateLimitSnapshot(dir); !ok || got.Timestamp != "02" {
			b.Fatal("incremental load")
		}
	}
}

type measuredRollout struct {
	*strings.Reader
	read int
}

func (m *measuredRollout) Read(p []byte) (int, error) {
	n, err := m.Reader.Read(p)
	m.read += n
	return n, err
}

func TestRolloutReadsOnlyAppendedBytes(t *testing.T) {
	prefix := strings.Repeat("irrelevant", 100000)
	suffix := quotaLine("05")
	path := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(path, []byte(prefix+suffix), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	reader := &measuredRollout{Reader: strings.NewReader(prefix + suffix)}
	r, err := readRolloutFrom(reader, rollout{info: info, offset: int64(len(prefix))})
	if err != nil || reader.read != len(suffix) || r.latest.Timestamp != "05" {
		t.Fatal("unexpected incremental read", reader.read, err)
	}
}
