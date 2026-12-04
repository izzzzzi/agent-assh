package forward

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/izzzzzi/agent-assh/internal/transport"
)

type Spec struct {
	Host          string
	User          string
	Port          int
	Identity      string
	Jump          string
	TimeoutSecond int
	HostKeyPolicy string
	Batch         bool
	ControlSocket string
	Persist       time.Duration
	Local         []string
	Remote        []string
	Dynamic       []string
}

// ControlSocketPath locates the ssh control socket inside the state dir.
// Unix socket paths are limited to ~104 bytes on macOS (sun_path), so a long
// state dir or session name falls back to a short hashed path in the system
// temp dir — a socket that does not fit would make every forward fail to
// start with a cryptic "bad address" error.
func ControlSocketPath(baseDir string, name string) string {
	path := filepath.Join(baseDir, "forward", "sockets", name+".sock")
	if len(path) <= 96 {
		return path
	}
	sum := sha256.Sum256([]byte(baseDir + ":" + name))
	return filepath.Join(os.TempDir(), fmt.Sprintf("assh-fwd-%x.sock", sum[:8]))
}

func StartArgs(spec Spec) []string {
	args := commonArgs(spec)
	// Without ExitOnForwardFailure ssh backgrounds itself and reports success
	// even when the port could not be bound.
	args = append(args, "-N", "-f", "-M", "-S", spec.ControlSocket, "-o", "ExitOnForwardFailure=yes")
	if spec.Persist > 0 {
		args = append(args, "-o", "ControlPersist="+spec.Persist.String())
	}
	for _, rule := range spec.Local {
		args = append(args, "-L", rule)
	}
	for _, rule := range spec.Remote {
		args = append(args, "-R", rule)
	}
	for _, rule := range spec.Dynamic {
		args = append(args, "-D", rule)
	}
	args = append(args, "--", target(spec.User, spec.Host))
	return args
}

func ControlArgs(spec Spec, operation string) []string {
	args := commonArgs(spec)
	args = append(args, "-S", spec.ControlSocket, "-O", operation, "--", target(spec.User, spec.Host))
	return args
}

func Command(spec Spec) transport.SSHCommand {
	return transport.SSHCommand{
		Host:          spec.Host,
		User:          spec.User,
		Port:          spec.Port,
		Identity:      spec.Identity,
		Jump:          spec.Jump,
		TimeoutSecond: spec.TimeoutSecond,
		HostKeyPolicy: spec.HostKeyPolicy,
	}
}

func commonArgs(spec Spec) []string {
	args := make([]string, 0, 16)
	if spec.Port != 0 && spec.Port != 22 {
		args = append(args, "-p", strconv.Itoa(spec.Port))
	}
	if spec.Identity != "" {
		args = append(args, "-i", spec.Identity)
	}
	if spec.Jump != "" {
		args = append(args, "-J", spec.Jump)
	}
	if spec.TimeoutSecond > 0 {
		args = append(args, "-o", "ConnectTimeout="+strconv.Itoa(spec.TimeoutSecond))
	}
	if spec.Batch {
		args = append(args, "-o", "BatchMode=yes")
	}
	if value := transport.StrictHostKeyChecking(spec.HostKeyPolicy); value != "" {
		args = append(args, "-o", "StrictHostKeyChecking="+value)
	}
	return args
}

func target(user string, host string) string {
	if user == "" {
		return host
	}
	return user + "@" + host
}
