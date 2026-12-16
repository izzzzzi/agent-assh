package redact

import (
	"bytes"
	"testing"
)

func TestTailMasksAcrossChunksAndBoundsMemory(t *testing.T) {
	var tail Tail
	for _, p := range []string{"-----BEGIN PRIV", "ATE KEY-----\n", "secret-data\n", "-----END PRIVATE KEY-----\n"} {
		_, _ = tail.Write([]byte(p))
	}
	if !tail.Masked || bytes.Contains(tail.Bytes(), []byte("secret-data")) {
		t.Fatal("lost PEM state")
	}
	for i := 0; i < 200; i++ {
		_, _ = tail.Write(bytes.Repeat([]byte("long"), 4096))
	}
	_, _ = tail.Write([]byte("\nlast\n"))
	if !tail.Truncated || len(tail.Bytes()) > 2*tailWindow || !bytes.HasSuffix(tail.Bytes(), []byte("last\n")) {
		t.Fatal("unbounded or missing tail")
	}
}
