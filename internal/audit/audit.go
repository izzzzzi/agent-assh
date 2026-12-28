package audit

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// maxAuditFileBytes caps the active audit log. When Write sees the file at or
// past this size it is rotated to <path>.1 before appending, so the log stays
// bounded without losing the most recent history. It is a package variable so
// tests can exercise rotation without writing 10 MiB.
var maxAuditFileBytes int64 = 10 << 20

type Event struct {
	Timestamp   time.Time `json:"ts"`
	Action      string    `json:"action"`
	SID         string    `json:"sid,omitempty"`
	Host        string    `json:"host,omitempty"`
	User        string    `json:"user,omitempty"`
	CommandHash string    `json:"command_hash,omitempty"`
	ExitCode    int       `json:"exit_code,omitempty"`
	StdoutLines int       `json:"stdout_lines,omitempty"`
	StderrLines int       `json:"stderr_lines,omitempty"`
	// RawLines and ServedLines track the metadata-first token economy: how many
	// lines existed versus how many were served to the agent on a read. Only read
	// actions populate them; `audit --savings` filters by action and treats a
	// missing field as 0, so omitempty here does not skew aggregation.
	RawLines    int `json:"raw_lines,omitempty"`
	ServedLines int `json:"served_lines,omitempty"`
	// Safety policy fields are populated only when a deny-only policy overlay
	// blocks a command, so operators can audit which policy fired.
	SafetyRule       string `json:"safety_rule,omitempty"`
	SafetyPolicyPath string `json:"safety_policy_path,omitempty"`
	SafetyPolicyHash string `json:"safety_policy_hash,omitempty"`
}

func Write(path string, event Event) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	// Single-slot rotation: the previous generation is kept as <path>.1 and
	// anything older is dropped. The rename races no other writer because all
	// writers perform the same stat-then-rename-then-append sequence.
	if info, statErr := os.Stat(path); statErr == nil && info.Size() >= maxAuditFileBytes {
		if renameErr := os.Rename(path, path+".1"); renameErr != nil && !errors.Is(renameErr, os.ErrNotExist) {
			return renameErr
		}
	}

	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()

	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}

	data, err := json.Marshal(event)
	if err != nil {
		return err
	}

	if _, err := file.Write(append(data, '\n')); err != nil {
		return err
	}
	return nil
}

type Filter struct {
	Last   int
	SID    string
	Host   string
	Failed bool
}

// Read scans the whole log and returns matching events in file order.
// A positive Last bounds the number of matches kept in memory.
func Read(path string, filter Filter) ([]Event, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	events := make([]Event, 0)
	oldest := 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var event Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, err
		}
		if filter.Host != "" && event.Host != filter.Host {
			continue
		}
		if filter.SID != "" && event.SID != filter.SID {
			continue
		}
		if filter.Failed && event.ExitCode == 0 {
			continue
		}
		if filter.Last > 0 && len(events) == filter.Last {
			events[oldest] = event
			oldest = (oldest + 1) % len(events)
			continue
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if oldest != 0 {
		// Rotate the full ring back to file order in place.
		slices.Reverse(events[:oldest])
		slices.Reverse(events[oldest:])
		slices.Reverse(events)
	}
	return events, nil
}
