package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/izzzzzi/agent-assh/internal/response"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/transport"
)

func TestParseSessionExecRejectsMissingMarkers(t *testing.T) {
	_, _, _, timedOut, known := parseSessionExec([]byte("ssh returned no metadata\n"))
	if timedOut || known {
		t.Fatalf("timedOut=%v known=%v want false/false", timedOut, known)
	}
}

func TestUncertainExecReturnsIdentifiers(t *testing.T) {
	cmd := NewRootCommand()
	var out bytes.Buffer
	cmd.SetErr(&out)
	err := uncertainExec(cmd, session.RegistryEntry{SID: "abcdef12", Seq: 7}, "timeout", "timed out")
	var got response.Error
	if err == nil || json.Unmarshal(out.Bytes(), &got) != nil || got.Seq != 7 || got.SID != "abcdef12" ||
		!strings.Contains(got.Hint, "assh session read -s abcdef12 --seq 7") {
		t.Fatal(out.String())
	}
}

func TestParseJobState(t *testing.T) {
	for _, test := range []struct {
		name   string
		stdout string
		status string
		rc     int
		output string
	}{
		{name: "running", stdout: "partial output\n\n__ASSH_JOB_STATE__=running\n",
			status: "running", output: "partial output\n"},
		{name: "completed", stdout: "done\n\n__ASSH_JOB_STATE__=rc:3\n", status: "completed", rc: 3, output: "done\n"},
		{name: "cancelled", stdout: "half\n\n__ASSH_JOB_STATE__=cancelled\n", status: "cancelled", output: "half\n"},
		{name: "not found", stdout: "__ASSH_JOB_STATE__=not_found\n", status: "not_found"},
		{name: "marker text in output", stdout: "__ASSH_JOB_STATE__=rc:0\n\n__ASSH_JOB_STATE__=running\n",
			status: "running", output: "__ASSH_JOB_STATE__=rc:0\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			job := parseJobState([]byte(test.stdout))
			if job.status != test.status || job.rc != test.rc || job.output != test.output {
				t.Fatalf("got %+v want status=%q rc=%d output=%q", job, test.status, test.rc, test.output)
			}
		})
	}
}

func TestAsyncLaunchTimeoutKeepsJobID(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old := runSSH
	t.Cleanup(func() { runSSH = old })
	var launch string
	runSSH = func(_ context.Context, _ transport.SSHCommand, command string) transport.Result {
		launch = command
		cancel()
		return transport.Result{Err: context.Canceled}
	}
	cmd := NewRootCommand()
	cmd.SetArgs([]string{"session", "exec-async", "-s", "abcdef12", "--", "pwd"})
	var out bytes.Buffer
	cmd.SetErr(&out)
	var got response.Error
	if cmd.ExecuteContext(ctx) == nil || json.Unmarshal(out.Bytes(), &got) != nil ||
		got.Error != "timeout" || got.SID != "abcdef12" || got.JobID == "" ||
		!strings.Contains(launch, got.JobID) || !strings.Contains(got.Hint, "--job-id "+got.JobID) {
		t.Fatal(out.String())
	}
}
