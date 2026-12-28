package state

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/izzzzzi/agent-assh/internal/ids"
)

type OutputPage struct {
	Host       string `json:"-"`
	OK         bool   `json:"ok"`
	OutputID   string `json:"output_id"`
	Stream     string `json:"stream"`
	Offset     int    `json:"offset"`
	Limit      int    `json:"limit"`
	TotalLines int    `json:"total_lines"`
	HasMore    bool   `json:"has_more"`
	Content    string `json:"content"`
}

type OutputStore struct {
	dir string
}

func NewOutputStore(dir string) *OutputStore {
	return &OutputStore{dir: dir}
}

func (s *OutputStore) Write(id string, stdout, stderr []byte) error {
	return s.WriteForHost(id, stdout, stderr, "")
}

func (s *OutputStore) WriteForHost(id string, stdout, stderr []byte, host string) error {
	if !ids.Valid(id) {
		return errors.New("invalid output id")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return err
	}
	if err := writePrivateFile(s.path(id, "stdout"), stdout); err != nil {
		return err
	}
	if err := writePrivateFile(s.path(id, "stderr"), stderr); err != nil {
		return err
	}
	if host == "" {
		return nil
	}
	return writePrivateFile(filepath.Join(s.dir, id+".host"), []byte(host))
}

func (s *OutputStore) Read(id, stream string, offset, limit int) (OutputPage, error) {
	if !ids.Valid(id) {
		return OutputPage{}, errors.New("invalid output id")
	}
	if stream != "stdout" && stream != "stderr" {
		return OutputPage{}, errors.New("invalid output stream")
	}
	if offset < 0 {
		return OutputPage{}, errors.New("offset must be non-negative")
	}
	if limit < 1 {
		return OutputPage{}, errors.New("limit must be at least 1")
	}

	host, _ := os.ReadFile(filepath.Join(s.dir, id+".host"))
	f, err := os.Open(s.path(id, stream))
	if err != nil {
		return OutputPage{}, err
	}
	defer func() { _ = f.Close() }()
	content, total, err := readPage(f, offset, limit)
	if err != nil {
		return OutputPage{}, err
	}
	if offset < total && limit > total-offset {
		limit = total - offset
	}
	return OutputPage{OK: true, OutputID: id, Host: string(host), Stream: stream,
		Offset: offset, Limit: limit, TotalLines: total, HasMore: total-offset > limit, Content: content}, nil
}

// Count whole blocks and locate individual newlines only at the page boundaries.
func readPage(src io.Reader, offset, limit int) (string, int, error) {
	reader := bufio.NewReaderSize(src, 64<<10)
	var body strings.Builder
	total := 0
	partial := false
	for {
		block, err := reader.Peek(reader.Size())
		if err != nil && err != io.EOF {
			return "", 0, err
		}
		if len(block) > 0 {
			next := total + bytes.Count(block, []byte{'\n'})
			if next >= offset && total-offset < limit {
				start := afterNewlines(block, offset-total)
				end := len(block)
				if next-offset >= limit {
					end = afterNewlines(block, limit-(total-offset))
				}
				body.Write(block[start:end])
			}
			total = next
			partial = block[len(block)-1] != '\n'
		}
		if err == io.EOF {
			if partial {
				total++
			}
			return body.String(), total, nil
		}
		_, _ = reader.Discard(len(block))
	}
}

func afterNewlines(block []byte, n int) int {
	pos := 0
	for ; n > 0; n-- {
		pos += bytes.IndexByte(block[pos:], '\n') + 1
	}
	return pos
}

func (s *OutputStore) path(id, stream string) string {
	if stream == "stderr" {
		return filepath.Join(s.dir, id+".err")
	}
	return filepath.Join(s.dir, id)
}

func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	// POSIX private modes are enforced on Unix. On Windows these modes are
	// best-effort; privacy relies on the per-user state directory.
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		if removeErr := os.Remove(path); removeErr != nil {
			return err
		}
		if err := os.Rename(tmpPath, path); err != nil {
			return err
		}
	}
	cleanup = false
	return os.Chmod(path, 0o600)
}
