package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/spf13/cobra"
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
	for seq := 1; seq <= e.Seq; seq++ {
		for _, stream := range []string{"stdout", "stderr"} {
			o := sessionReadOptions{sid: sid, seq: seq, stream: stream, limit: 1000}
			for {
				remoteCmd, err := session.ReadRemoteCommand(sid, seq, stream, o.offset, o.limit)
				if err != nil {
					return writeInvalidArgs(cmd, err.Error(), "")
				}
				remoteCmd = "test -s ~/.assh/sessions/" + sid + "/" + strconv.Itoa(seq) + ".rc || exit 3; " + remoteCmd
				res := runSSH(ctx, sessionSSHFromEntry(e, sshOptions{Batch: true}, 300), remoteCmd)
				if code := lifecycleResultErrorCode(ctx.Err(), res); code != "" {
					return writeError(cmd, code, fmt.Sprintf("could not fetch completed seq %d (%s)", seq, stream),
						"check for running commands or sequence gaps; omit --fetch for local pages")
				}
				content, total, _, missing := parseSessionRead(res.Stdout)
				if missing {
					return writeError(cmd, "output_not_found", fmt.Sprintf("missing seq %d %s", seq, stream), "")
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
