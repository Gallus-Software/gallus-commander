// Package sftptest provides an in-process SSH server with an SFTP subsystem
// for tests. It serves the real file system of the machine and accepts one
// user with a fixed password.
package sftptest

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Credentials accepted by the server.
const (
	User     = "tester"
	Password = "secret"
)

// Server is a running test server.
type Server struct {
	Host    string
	Port    int
	HostKey ssh.Signer
}

// Start starts a server on a free local port. It stops with the test.
func Start(t testing.TB) *Server {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == User && string(pw) == Password {
				return nil, nil
			}
			return nil, errors.New("access denied")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(conn, cfg)
		}
	}()
	return &Server{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, HostKey: signer}
}

// ExecCommand is the one command the server accepts with an "exec" request;
// it then speaks SFTP, like sftp-server does.
const ExecCommand = "test-sftp-server"

func serve(conn net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range requests {
				ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
				if req.Type == "exec" && len(req.Payload) > 4 {
					// A command that serves SFTP, like "sudo -n sftp-server"
					// on a real server; any other command fails.
					_ = req.Reply(true, nil)
					if string(req.Payload[4:]) != ExecCommand {
						_, _ = channel.Stderr().Write([]byte("command not found\n"))
						_ = channel.Close()
						continue
					}
					ok = true
				} else {
					_ = req.Reply(ok, nil)
				}
				if ok {
					if server, err := sftp.NewServer(channel); err == nil {
						_ = server.Serve()
					}
					_ = channel.Close()
				}
			}
		}()
	}
}
