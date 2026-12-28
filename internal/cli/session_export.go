package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/transport"
	"github.com/spf13/cobra"
)

const (
	exportPageLimit = 1000
	fetchHint       = "check for running commands or sequence gaps; omit --fetch for local pages"
)

func newSessionExportCommand() *cobra.Command {
	var sid string
	var output string
	var fetch bool
	cmd := &cobra.Command{
		Use:           "export",
		Short:         "Archive session output and transcript",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			if output == "" {
				output = filepath.Join(stateBaseDir(), "exports", sid+".tar.gz")
			}
			if fetch {
				if err := fetchOutputs(cmd, sid); err != nil {
					return err
				}
			}
			result, err := session.Export(stateBaseDir(), sid, output)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return writeError(cmd, "session_not_found", err.Error(), "")
				}
				return writeError(cmd, "internal_error", err.Error(), "")
			}
			return writeJSON(cmd, result)
		},
	}
	cmd.Flags().BoolVar(&fetch, "fetch", false, "download all numbered stdout and stderr pages before local export")
	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	cmd.Flags().StringVarP(&output, "output", "o", "", "archive output path")
	return cmd
}

// Never label a failed or still-running capture as a complete export.
func fetchOutputs(cmd *cobra.Command, sid string) error {
	e, err := session.LoadRegistry(stateBaseDir(), sid)
	if err != nil {
		return writeError(cmd, "session_not_found", err.Error(), "fetch before close")
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 300*time.Second)
	defer cancel()
	ssh := sessionSSHFromEntry(e, sshOptions{Batch: true}, 300)
	// PTY cleanup changes binary data.
	if ssh.ForcePTY {
		return fetchOutputPages(ctx, cmd, e, 1, e.Seq)
	}
	// Bound tar's argument list on long sessions.
	for first := 1; first <= e.Seq; {
		last := min(first+127, e.Seq)
		res := runSSH(ctx, ssh, exportRemoteCommand(sid, first, last))
		switch {
		case ctx.Err() != nil:
			return writeError(cmd, "timeout", ctx.Err().Error(), fetchHint)
		case res.ExitCode == 127:
			return fetchOutputPages(ctx, cmd, e, first, e.Seq)
		case res.ExitCode == 5 || errors.Is(res.Err, transport.ErrOutputLimit):
			if err := fetchOutputPages(ctx, cmd, e, first, last); err != nil {
				return err
			}
		case (res.ExitCode == 3 || res.ExitCode == 4) && len(res.Stdout) <= 32:
			for _, stream := range []string{"stdout", "stderr"} {
				seq := markerInt(string(res.Stdout), stream, 0)
				if seq < first || seq > last {
					continue
				}
				if res.ExitCode == 4 {
					return fetchStreamError(cmd, seq, stream, "output_not_found")
				}
				return fetchStreamError(cmd, seq, stream, "command_failed")
			}
			return writeError(cmd, "command_failed", "could not fetch completed outputs", fetchHint)
		default:
			if code := lifecycleResultErrorCode(ctx.Err(), res); code != "" {
				return writeError(cmd, code, fmt.Sprintf("could not fetch completed seq %d-%d", first, last), fetchHint)
			}
			if err := cacheExportBatch(ctx, cmd, sid, first, last, res.Stdout); err != nil {
				return err
			}
		}
		first = last + 1
	}
	return nil
}

func fetchStreamError(cmd *cobra.Command, seq int, stream, code string) error {
	if code == "output_not_found" {
		return writeError(cmd, code, fmt.Sprintf("missing seq %d %s", seq, stream), "")
	}
	return writeError(cmd, code, fmt.Sprintf("could not fetch completed seq %d (%s)", seq, stream), fetchHint)
}

func exportRemoteCommand(sid string, first, last int) string {
	// Reserve 1 MiB of the 32 MiB SSH buffer for headers and padding.
	return "command -v tar >/dev/null 2>&1 || exit 127; cd ~/.assh/sessions/" + sid + " || exit 3; " +
		"set --; i=" + strconv.Itoa(first) + "; while [ $i -le " + strconv.Itoa(last) + " ]; do " +
		"test -s $i.rc && read -r rc < $i.rc || { echo stdout=$i; exit 3; }; " +
		"test -f $i.out || { echo stdout=$i; exit 4; }; " +
		"test -f $i.err || { echo stderr=$i; exit 4; }; " +
		"set -- \"$@\" $i.out $i.err; i=$((i+1)); done; " +
		"size=$(wc -c \"$@\" | awk 'END{print $1}') || exit 127; " +
		"test \"$size\" -le " + strconv.Itoa(31<<20) + " || exit 5; " +
		"COPYFILE_DISABLE=1 tar -cf - \"$@\""
}

type fetchedOutput struct {
	opts sessionReadOptions
	data []byte
}

// Check the whole batch before changing any cached pages. Only use locally generated names.
func parseExportBatch(sid string, first, last int, body []byte) []fetchedOutput {
	r := bytes.NewReader(body)
	tr := tar.NewReader(r)
	var outputs []fetchedOutput
	for seq := first; seq <= last; seq++ {
		for _, stream := range []struct{ name, ext string }{{"stdout", ".out"}, {"stderr", ".err"}} {
			h, err := tr.Next()
			if err != nil || h.Typeflag != tar.TypeReg || h.Name != strconv.Itoa(seq)+stream.ext || h.Size > int64(r.Len()) {
				return nil
			}
			// Only contiguous files can reuse the SSH buffer. Reject expanded sparse data.
			start := len(body) - r.Len()
			n, err := io.Copy(io.Discard, tr)
			if err != nil || n != h.Size || start+int(n) != len(body)-r.Len() {
				return nil
			}
			outputs = append(outputs, fetchedOutput{
				opts: sessionReadOptions{sid: sid, seq: seq, stream: stream.name, limit: exportPageLimit},
				data: body[start : start+int(n)],
			})
		}
	}
	// Next accepts EOF without a trailer. Require padding and both zero blocks.
	if len(body)%512 != 0 || r.Len() < 1024 || len(bytes.TrimRight(body[len(body)-r.Len():], "\x00")) != 0 {
		return nil
	}
	return outputs
}

func cacheExportBatch(ctx context.Context, cmd *cobra.Command, sid string, first, last int, body []byte) error {
	outputs := parseExportBatch(sid, first, last, body)
	if outputs == nil {
		return writeError(cmd, "command_failed", "invalid or incomplete session output archive", fetchHint)
	}
	for _, output := range outputs {
		o, data := output.opts, output.data
		total := countLines(data)
		for {
			if ctx.Err() != nil {
				return writeError(cmd, "timeout", ctx.Err().Error(), fetchHint)
			}
			rest := data
			for n := 0; n < o.limit && len(rest) > 0; n++ {
				_, rest, _ = bytes.Cut(rest, []byte{'\n'})
			}
			content, _ := applyReadRedaction(string(data[:len(data)-len(rest)]), false)
			if err := persistSessionReadOutput(o, content, total); err != nil {
				return writeError(cmd, "internal_error", err.Error(), "")
			}
			if len(rest) == 0 {
				break
			}
			o.offset += o.limit
			data = rest
		}
	}
	return nil
}

func fetchOutputPages(ctx context.Context, cmd *cobra.Command, e session.RegistryEntry, first, last int) error {
	sid := e.SID
	for seq := first; seq <= last; seq++ {
		for _, stream := range []string{"stdout", "stderr"} {
			o := sessionReadOptions{sid: sid, seq: seq, stream: stream, limit: exportPageLimit}
			for {
				remoteCmd, err := session.ReadRemoteCommand(sid, seq, stream, o.offset, o.limit)
				if err != nil {
					return writeInvalidArgs(cmd, err.Error(), "")
				}
				remoteCmd = "test -s ~/.assh/sessions/" + sid + "/" + strconv.Itoa(seq) + ".rc || exit 3; " + remoteCmd
				res := runSSH(ctx, sessionSSHFromEntry(e, sshOptions{Batch: true}, 300), remoteCmd)
				if code := lifecycleResultErrorCode(ctx.Err(), res); code != "" {
					return fetchStreamError(cmd, seq, stream, code)
				}
				content, total, _, missing := parseSessionRead(res.Stdout)
				if missing {
					return fetchStreamError(cmd, seq, stream, "output_not_found")
				}
				content, _ = applyReadRedaction(content, false)
				if err := persistSessionReadOutput(o, content, total); err != nil {
					return writeError(cmd, "internal_error", err.Error(), "")
				}
				o.offset += o.limit
				if o.offset >= total {
					break
				}
			}
		}
	}
	return nil
}
