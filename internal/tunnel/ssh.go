// Package tunnel owns the optional SSH jump-host connection used by the MySQL dialer.
package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func Connect(cfg *config.SSHConfig) (*ssh.Client, error) {
	auth, err := authMethods(cfg)
	if err != nil {
		return nil, err
	}
	clientCfg := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback(cfg.HostKeyFingerprint),
		Timeout:         10 * time.Second,
	}
	return ssh.Dial("tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)), clientCfg)
}

// DialFunc returns the dialer for the MySQL driver; the caller manages the ssh.Client lifetime.
func DialFunc(client *ssh.Client) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialConn(ctx, func() (net.Conn, error) { return client.Dial(network, addr) })
	}
}

// dialConn honors ctx even though ssh.Client.Dial has none: the tool call returns at
// the deadline, and an abandoned dial's connection closes when it eventually lands.
func dialConn(ctx context.Context, dial func() (net.Conn, error)) (net.Conn, error) {
	type dialResult struct {
		conn net.Conn
		err  error
	}
	ch := make(chan dialResult, 1)
	go func() {
		conn, err := dial()
		ch <- dialResult{conn, err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.conn != nil {
				r.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

func authMethods(cfg *config.SSHConfig) ([]ssh.AuthMethod, error) {
	if cfg.Key != "" {
		data, err := os.ReadFile(expandHome(cfg.Key))
		if err != nil {
			return nil, fmt.Errorf("failed to read SSH private key: %w", err)
		}
		var signer ssh.Signer
		if cfg.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(cfg.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(data)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to parse SSH private key: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}

	socket := cfg.Agent
	if socket == "" {
		socket = os.Getenv("SSH_AUTH_SOCK")
	}
	if socket == "" {
		return nil, errors.New("source.ssh requires key or agent, and SSH_AUTH_SOCK is not set")
	}
	conn, err := net.Dial("unix", expandHome(socket))
	if err != nil {
		return nil, fmt.Errorf("failed to connect to SSH agent: %w", err)
	}
	signers, err := agent.NewClient(conn).Signers()
	if err != nil || len(signers) == 0 {
		return nil, fmt.Errorf("SSH agent has no usable signing keys: %v", err)
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, nil
}

// Verification is skipped only when no fingerprint is configured; the warning makes that tradeoff explicit.
func hostKeyCallback(expected string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		actual := ssh.FingerprintSHA256(key)
		if expected == "" {
			fmt.Fprintf(os.Stderr, "warning: host_key_fingerprint is not configured; jump host identity is not verified (%s)\n", actual)
			return nil
		}
		if actual != expected {
			return fmt.Errorf("jump host key mismatch: expected %s, got %s", expected, actual)
		}
		return nil
	}
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return home + strings.TrimPrefix(path, "~")
		}
	}
	return path
}
