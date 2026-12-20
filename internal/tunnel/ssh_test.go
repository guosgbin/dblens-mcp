package tunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/config"
	"golang.org/x/crypto/ssh"
)

type watchedConn struct {
	net.Conn
	closed chan struct{}
	once   sync.Once
}

func (c *watchedConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

// The tool call must return at the context deadline even while the dial itself is
// stuck on a black-holed MySQL address behind the jump host.
func TestDialConnHonorsContext(t *testing.T) {
	closed := make(chan struct{})
	pc, peer := net.Pipe()
	defer peer.Close()
	dial := func() (net.Conn, error) {
		time.Sleep(300 * time.Millisecond)
		return &watchedConn{Conn: pc, closed: closed}, nil
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	conn, err := dialConn(ctx, dial)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("dialConn returned after %v", elapsed)
	}
	if conn != nil {
		t.Fatal("a timed-out dial must not return a connection")
	}
	// The abandoned dial's connection is closed when it eventually lands.
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("abandoned dial connection was not closed")
	}
}

func TestDialConnReturnsSuccess(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c2.Close()
	conn, err := dialConn(context.Background(), func() (net.Conn, error) { return c1, nil })
	if err != nil || conn != c1 {
		t.Fatalf("dialConn: %v, %v", conn, err)
	}
}

// An in-process SSH server whose channel opens are never answered keeps client.Dial
// pending forever, which is what a black-holed MySQL address does behind a jump host.
// The dialer must return at the context deadline and leave no open connection.
func TestDialFuncReturnsAtDeadline(t *testing.T) {
	// GenerateKey returns (PublicKey, PrivateKey, error).
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}

	serverCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, _ ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil },
	}
	serverCfg.AddHostKey(mustSigner(t, key))
	li, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer li.Close()
	go func() {
		for {
			c, err := li.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				sconn, chans, reqs, err := ssh.NewServerConn(c, serverCfg)
				if err != nil {
					return
				}
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for range chans {
				}
			}(c)
		}
	}()

	port := li.Addr().(*net.TCPAddr).Port
	client, err := Connect(&config.SSHConfig{Host: "127.0.0.1", Port: port, User: "t", Key: keyPath})
	if err != nil {
		t.Fatalf("ssh connect: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	conn, err := DialFunc(client)(ctx, "tcp", "10.255.255.1:3306")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got conn=%v err=%v", conn, err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("dial ignored the context: returned after %v", elapsed)
	}
}

func mustSigner(t *testing.T, key ed25519.PrivateKey) ssh.Signer {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}
