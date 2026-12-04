package cli

import (
	"github.com/izzzzzi/agent-assh/internal/bootstrap"
	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/transport"
	"github.com/spf13/cobra"
)

type sshOptions struct {
	Host          string
	User          string
	Port          int
	Identity      string
	Jump          string
	TimeoutSecond int
	HostKeyPolicy string
	ForcePTY      bool
	Batch         bool
}

func defaultSSHOptions() sshOptions {
	return sshOptions{
		User:          "root",
		Port:          22,
		TimeoutSecond: 300,
		HostKeyPolicy: "accept-new",
	}
}

func bindSSHOptions(cmd *cobra.Command, opts *sshOptions, cfg sshOptionFlags) {
	if cfg.host {
		cmd.Flags().StringVarP(&opts.Host, "host", "H", opts.Host, "SSH host")
	}
	if cfg.user {
		cmd.Flags().StringVarP(&opts.User, "user", "u", opts.User, "SSH user")
	}
	if cfg.port {
		cmd.Flags().IntVarP(&opts.Port, "port", "p", opts.Port, "SSH port")
	}
	if cfg.identity {
		cmd.Flags().StringVarP(&opts.Identity, "identity", "i", opts.Identity, "SSH identity file")
	}
	if cfg.jump {
		cmd.Flags().StringVarP(&opts.Jump, "jump", "J", opts.Jump, "SSH jump host")
	}
	if cfg.timeout {
		cmd.Flags().IntVarP(&opts.TimeoutSecond, "timeout", "t", opts.TimeoutSecond, "timeout in seconds")
	}
	if cfg.hostKeyPolicy {
		cmd.Flags().StringVar(&opts.HostKeyPolicy, "host-key-policy", opts.HostKeyPolicy,
			"host key policy: accept-new, strict, no-check")
	}
	if cfg.forcePTY {
		cmd.Flags().BoolVar(&opts.ForcePTY, "force-pty", false, "force PTY allocation (-tt) for hosts that reject -T")
	}
	if !cfg.noBatch {
		cmd.Flags().BoolVar(&opts.Batch, "batch", false,
			"add -o BatchMode=yes so ssh fails instead of prompting for a password or passphrase")
	}
}

type sshOptionFlags struct {
	host          bool
	user          bool
	port          bool
	identity      bool
	jump          bool
	timeout       bool
	hostKeyPolicy bool
	forcePTY      bool
	// noBatch suppresses --batch. It is deliberately the inverted default: every
	// ordinary command offers BatchMode, and only the first-login commands opt
	// out, because they may legitimately need the password prompt that BatchMode
	// disables.
	noBatch bool
}

func standardSSHOptionFlags() sshOptionFlags {
	return sshOptionFlags{
		host:          true,
		user:          true,
		port:          true,
		identity:      true,
		jump:          true,
		timeout:       true,
		hostKeyPolicy: true,
		forcePTY:      true,
	}
}

// bootstrapSSHOptionFlags is standardSSHOptionFlags without --batch. BatchMode
// disables the password prompt, which is exactly what a first-login command may
// need, so the flag is not offered where -E is the point of the command.
func bootstrapSSHOptionFlags() sshOptionFlags {
	flags := standardSSHOptionFlags()
	flags.noBatch = true
	return flags
}

func (o sshOptions) validate(requireHost bool) error {
	if requireHost && o.Host == "" {
		return validationError("host required")
	}
	if o.Port < 1 || o.Port > 65535 {
		return validationError("port must be between 1 and 65535")
	}
	if o.TimeoutSecond < 1 {
		return validationError("timeout must be greater than 0")
	}
	if !validHostKeyPolicy(o.HostKeyPolicy) {
		return validationError("invalid host key policy")
	}
	return nil
}

func (o sshOptions) command() transport.SSHCommand {
	return transport.SSHCommand{
		Host:          o.Host,
		User:          o.User,
		Port:          o.Port,
		Identity:      o.Identity,
		Jump:          o.Jump,
		TimeoutSecond: o.TimeoutSecond,
		HostKeyPolicy: o.HostKeyPolicy,
		ForcePTY:      o.ForcePTY,
		Batch:         o.Batch,
	}
}

func (o sshOptions) applyToBootstrapRequest(req *bootstrap.Request) {
	req.Host = o.Host
	req.User = o.User
	req.Port = o.Port
	req.Identity = o.Identity
	req.Jump = o.Jump
	req.HostKeyPolicy = o.HostKeyPolicy
	req.ForcePTY = o.ForcePTY
}

// sshOptionsFromEntry maps a registered session back onto SSH connection
// options, so one-off commands can reuse its connection parameters through
// --sid instead of restating -H/-u/-i. TimeoutSecond gets the same default as
// an explicit command; Batch stays off because the session's key-based auth is
// already in place and --batch remains available for callers that want it.
func sshOptionsFromEntry(entry session.RegistryEntry) sshOptions {
	return sshOptions{
		Host:          entry.Host,
		User:          entry.User,
		Port:          entry.Port,
		Identity:      entry.Identity,
		Jump:          entry.Jump,
		TimeoutSecond: 300,
		HostKeyPolicy: entry.HostKeyPolicy,
		ForcePTY:      entry.ForcePTY,
	}
}

// applySessionTarget retargets ssh options at the registered session sid. An
// empty sid leaves the options untouched. Because defaultSSHOptions pre-fills
// user and port, "fill only empty fields" would never let the entry's user or
// port through, so every connection field is overwritten from the entry unless
// the user passed the matching flag explicitly — `--sid X -H other-host` must
// keep meaning what it says.
func applySessionTarget(cmd *cobra.Command, ssh *sshOptions, sid string) error {
	if sid == "" {
		return nil
	}
	if !remote.SafeSID(sid) {
		return writeInvalidArgs(cmd, "--sid must be a valid session id", "")
	}
	entry, err := session.LoadRegistry(stateBaseDir(), sid)
	if err != nil {
		return writeError(cmd, "session_not_found", err.Error(), "")
	}
	fromEntry := sshOptionsFromEntry(entry)
	if !cmd.Flags().Changed("host") {
		ssh.Host = fromEntry.Host
	}
	if !cmd.Flags().Changed("user") {
		ssh.User = fromEntry.User
	}
	if !cmd.Flags().Changed("port") {
		ssh.Port = fromEntry.Port
	}
	if !cmd.Flags().Changed("identity") {
		ssh.Identity = fromEntry.Identity
	}
	if !cmd.Flags().Changed("jump") {
		ssh.Jump = fromEntry.Jump
	}
	if !cmd.Flags().Changed("host-key-policy") {
		ssh.HostKeyPolicy = fromEntry.HostKeyPolicy
	}
	if !cmd.Flags().Changed("force-pty") {
		ssh.ForcePTY = fromEntry.ForcePTY
	}
	return nil
}

type validationError string

func (e validationError) Error() string { return string(e) }
