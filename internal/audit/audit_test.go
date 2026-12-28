package audit

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteOmitsCommandText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")

	if err := Write(path, Event{
		Action:      "exec",
		Host:        "h",
		User:        "root",
		CommandHash: "abc",
	}); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	var entry map[string]any
	if err := json.Unmarshal(data, &entry); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	if _, ok := entry["command"]; ok {
		t.Fatalf("audit entry contains command key: %s", data)
	}
}

func TestReadFiltersAuditEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	events := []Event{
		{Action: "exec", Host: "a.example", ExitCode: 0},
		{Action: "exec", Host: "a.example", ExitCode: 2},
		{Action: "exec", Host: "b.example", ExitCode: 1},
	}
	for _, event := range events {
		if err := Write(path, event); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	got, err := Read(path, Filter{Last: 10, Host: "a.example", Failed: true})
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if len(got) != 1 || got[0].Host != "a.example" || got[0].ExitCode != 2 {
		t.Fatalf("unexpected events: %#v", got)
	}
}

func TestReadFiltersAuditEventsBySID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	events := []Event{
		{Action: "session_exec", SID: "abcdef12", Host: "a.example"},
		{Action: "session_exec", SID: "abcdef13", Host: "a.example"},
		{Action: "session_exec", Host: "a.example"},
	}
	for _, event := range events {
		if err := Write(path, event); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	got, err := Read(path, Filter{SID: "abcdef12"})
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if len(got) != 1 || got[0].SID != "abcdef12" {
		t.Fatalf("unexpected events: %#v", got)
	}
}

func TestReadMissingAndEmptyFilesReturnEmptySlice(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, path string)
	}{
		{
			name: "missing",
		},
		{
			name: "empty",
			setup: func(t *testing.T, path string) {
				t.Helper()
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audit.jsonl")
			if test.setup != nil {
				test.setup(t, path)
			}

			got, err := Read(path, Filter{})
			if err != nil {
				t.Fatalf("Read() error = %v", err)
			}
			if got == nil {
				t.Fatalf("Read() returned nil slice")
			}
			if len(got) != 0 {
				t.Fatalf("Read() returned %d events, want 0: %#v", len(got), got)
			}
		})
	}
}

func TestReadMalformedJSONLReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, []byte("{bad json}\n{}\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	for _, last := range []int{0, 1} {
		if _, err := Read(path, Filter{Last: last}); err == nil {
			t.Fatalf("Last=%d: expected error for malformed first entry", last)
		}
	}
}

func TestReadAppliesLastAfterFilters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	events := []Event{
		{Action: "exec", Host: "a.example", ExitCode: 1},
		{Action: "exec", Host: "b.example", ExitCode: 1},
		{Action: "exec", Host: "a.example", ExitCode: 2},
		{Action: "exec", Host: "a.example", ExitCode: 3},
	}
	for _, event := range events {
		if err := Write(path, event); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	got, err := Read(path, Filter{Last: 2, Host: "a.example", Failed: true})
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if len(got) != 2 || got[0].ExitCode != 2 || got[1].ExitCode != 3 {
		t.Fatalf("unexpected events: %#v", got)
	}
}

func TestReadFailedExcludesZeroExitCodeAndIncludesNonZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	events := []Event{
		{Action: "exec", Host: "a.example"},
		{Action: "exec", Host: "a.example", ExitCode: 0},
		{Action: "exec", Host: "a.example", ExitCode: 1},
	}
	for _, event := range events {
		if err := Write(path, event); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	got, err := Read(path, Filter{Failed: true})
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if len(got) != 1 || got[0].ExitCode != 1 {
		t.Fatalf("unexpected events: %#v", got)
	}
}

func TestWriteRotatesAtMaxFileSize(t *testing.T) {
	old := maxAuditFileBytes
	t.Cleanup(func() { maxAuditFileBytes = old })
	maxAuditFileBytes = 100

	path := filepath.Join(t.TempDir(), "audit.jsonl")
	for i := 0; i < 5; i++ {
		if err := Write(path, Event{Action: "exec", Host: "a.example", ExitCode: i}); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	backup, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("expected rotated backup: %v", err)
	}
	if backup.Size() == 0 {
		t.Fatalf("rotated backup is empty")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected fresh audit file: %v", err)
	}
	if info.Size() >= backup.Size() {
		t.Fatalf("fresh audit file (%d) should be smaller than rotated backup (%d)", info.Size(), backup.Size())
	}
}

func TestReadLastStreamsLargeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	const total = 2000
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	for i := 0; i < total; i++ {
		event := Event{Action: "exec", Host: "a.example", ExitCode: i}
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatalf("Marshal() error = %v", err)
		}
		if _, err := file.Write(append(data, '\n')); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	for _, last := range []int{1, 3, 4, total, math.MaxInt} {
		got, err := Read(path, Filter{Last: last})
		if err != nil {
			t.Fatalf("Last=%d: Read() error = %v", last, err)
		}
		want := min(last, total)
		if len(got) != want {
			t.Fatalf("Last=%d: got %d events, want %d", last, len(got), want)
		}
		for i, event := range got {
			if event.ExitCode != total-want+i {
				t.Fatalf("Last=%d: event %d has ExitCode %d, want %d", last, i, event.ExitCode, total-want+i)
			}
		}
	}
}

func BenchmarkReadLast(b *testing.B) {
	path := filepath.Join(b.TempDir(), "audit.jsonl")
	line := []byte(`{"ts":"2026-01-03T01:02:03Z","action":"read","host":"test","raw_lines":100,"served_lines":50}` + "\n")
	if err := os.WriteFile(path, bytes.Repeat(line, 10000), 0o600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := Read(path, Filter{Last: 4000})
		if err != nil || len(got) != 4000 {
			b.Fatalf("Read() returned %d events, err = %v", len(got), err)
		}
	}
}
